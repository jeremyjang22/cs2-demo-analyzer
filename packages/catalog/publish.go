package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/iam"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/store"
)

// IndexKey is where the Worker reads the catalogue.
const IndexKey = "data/index.json"

// ViewersKey is where the Worker reads who holds the viewing permissions:
// {"pros.view": ["<steamid>", ...]}, generated from the grants like the index
// from the rows. Outside data/ on purpose: the Worker serves only data/*, so
// this list of accounts is never served to anyone.
//
// The Worker decides from it on every payload request, without the API (which
// may be asleep), so it must follow every change to who holds pros.view: any
// publish rewrites it, and so does each site role change (PublishViewers).
// Missing, the Worker lets nobody through - the closed way to be wrong.
const ViewersKey = "access/viewers.json"

// Publisher puts demos on the site: payloads to the bucket, rows to the
// database, and the index regenerated from the rows - the demos', and the
// pro catalogue's, read afresh each time.
type Publisher struct {
	DB    *pgxpool.Pool
	Store *store.Store
	Log   io.Writer
}

// FromEnv connects to DATABASE_URL and the R2 bucket. Close it when done.
func FromEnv(ctx context.Context) (*Publisher, error) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return nil, errors.New("DATABASE_URL is not set (packages/api/.env, see docs/uploads.md)")
	}
	st, err := store.FromEnv()
	if err != nil {
		return nil, err
	}
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("database: %w", err)
	}
	return &Publisher{DB: pool, Store: st, Log: io.Discard}, nil
}

func (p *Publisher) Close() { p.DB.Close() }

func (p *Publisher) logf(format string, args ...any) { fmt.Fprintf(p.Log, format, args...) }

// Folder is an exported demo on disk: <name>/movement.json, and optionally
// analytics.json, rounds.json and info.json beside it - what demo-export
// writes.
type Folder struct {
	Dir      string
	Name     string
	Movement []byte
	Info     Info
	Measured Measured
	Demo     Demo // the declaration it will be published with
	New      bool // not in the catalogue before
}

// Extras are the files beside movement.json that a publish uploads when they
// are there: the analytics page, every player's rounds for a pro's Rounds
// tab (packages/rounds), and the keys they held (packages/keys).
var Extras = []string{"analytics.json", "rounds.json", "keys.json"}

// ReadFolder reads and measures an exported demo. Nothing is published.
func ReadFolder(dir string) (*Folder, error) {
	f := &Folder{Dir: dir, Name: filepath.Base(filepath.Clean(dir))}
	if err := CheckName(f.Name); err != nil {
		return nil, err
	}
	var err error
	if f.Movement, err = os.ReadFile(filepath.Join(dir, "movement.json")); err != nil {
		return nil, fmt.Errorf("%s: %w", f.Name, err)
	}
	if f.Measured, err = Measure(f.Movement); err != nil {
		return nil, fmt.Errorf("%s: %w", f.Name, err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "info.json")); err == nil {
		if f.Info, err = ParseInfo(b); err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name, err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return f, nil
}

// Put publishes exported demos. Every folder is read and checked before
// anything is uploaded, so one bad info.json publishes nothing rather than
// half a batch. A demo already in the catalogue keeps whatever its info.json
// does not declare (Demo.Apply).
func (p *Publisher) Put(ctx context.Context, dirs []string) ([]*Folder, error) {
	var folders []*Folder
	for _, dir := range dirs {
		f, err := ReadFolder(dir)
		if err != nil {
			return nil, err
		}
		existing, err := Load(ctx, p.DB, f.Name)
		if err != nil {
			return nil, err
		}
		f.Demo = Demo{Name: f.Name, Visibility: "private"}
		if existing != nil {
			f.Demo = existing.Demo
		} else {
			f.New = true
		}
		f.Demo.Apply(f.Info)
		if problems := f.Demo.Problems(); len(problems) > 0 {
			return nil, fmt.Errorf("%s: nothing was published: %s", f.Name, problems[0])
		}
		folders = append(folders, f)
	}

	// The index this ends with must be publishable, so find out before
	// uploading anything rather than after. The demos being put may be
	// missing from the catalogue now; they will not be by the end.
	names := make([]string, len(folders))
	for i, f := range folders {
		names[i] = f.Name
	}
	if _, err := p.Preview(ctx, names...); err != nil {
		return nil, fmt.Errorf("nothing was published: %w", err)
	}

	// Payloads first, rows second: a demo is never listed before its files
	// are there to serve.
	p.logf("publishing to r2://%s\n", p.Store.Bucket())
	for _, f := range folders {
		if err := p.Store.Put(ctx, "data/"+f.Name+"/movement.json", f.Movement, "application/json"); err != nil {
			return nil, err
		}
		// Optional: a demo without them still replays. Its analytics page
		// says there is nothing published, and a pro's Rounds tab leaves the
		// game out and says so; both come back with a re-export.
		for _, extra := range Extras {
			if b, err := os.ReadFile(filepath.Join(f.Dir, extra)); err == nil {
				if err := p.Store.Put(ctx, "data/"+f.Name+"/"+extra, b, "application/json"); err != nil {
					return nil, err
				}
			} else if !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
		}
		p.logf("  uploaded data/%s/  %d KB\n", f.Name, f.Measured.KB)
	}

	tx, err := p.DB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	for _, f := range folders {
		if err := Save(ctx, tx, f.Demo, f.Measured); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	for _, f := range folders {
		verb := "replaced"
		if f.New {
			verb = "added"
		}
		p.logf("  %s %s  [%s]\n", verb, f.Name, f.Demo.Audience())
	}
	change, err := p.Publish(ctx)
	if err != nil {
		return folders, fmt.Errorf("saved, but the index was not republished (run demo-catalog publish): %w", err)
	}
	p.logf("wrote r2://%s/%s\n", p.Store.Bucket(), IndexKey)
	change.Print(p.Log)
	return folders, nil
}

// Audience is who d is shown to, for the line that says what is being
// published - so it also says to whom.
func (d Demo) Audience() string {
	switch {
	case d.Visibility == "public" && d.Sample:
		return "public, and shown signed out (sample)"
	case d.Visibility == "public":
		return "public: every signed-in account"
	case d.Visibility == "pros":
		return "pros: accounts with the pro-viewer role"
	case d.Owner == "":
		return d.Visibility + ", NO OWNER: nobody can open it"
	default:
		return d.Visibility + " to " + d.Owner
	}
}

// Print writes what changed, one line per kind of change.
func (c Change) Print(w io.Writer) {
	say := func(label string, names []string) {
		if len(names) > 0 {
			fmt.Fprintf(w, "  %s: %s\n", label, strings.Join(names, ", "))
		}
	}
	say("listed", c.Added)
	say("updated", c.Changed)
	say("unlisted", c.Removed)
	if c.ProsChanged {
		fmt.Fprintln(w, "  the pro catalogue changed")
	}
	if len(c.Added)+len(c.Changed)+len(c.Removed) == 0 && !c.ProsChanged {
		fmt.Fprintln(w, "  no change to the index")
	}
	fmt.Fprintf(w, "  %d demo(s) and %d pro(s) in the index\n", c.Total, c.Pros)
	fmt.Fprintf(w, "  %d account(s) may see the pros' demos\n", c.ProViewers)
}

// Change is what a publish did to the index, by demo name, whether the pro
// catalogue in it changed, and how many accounts the viewers list lets see
// the pros' demos.
type Change struct {
	Added, Changed, Removed []string
	Total                   int
	ProsChanged             bool
	Pros                    int
	ProViewers              int
}

// Publish regenerates data/index.json from the database and writes it to
// the bucket.
//
// Serialised by an advisory lock held across reading the rows and writing the
// file. Without it two publishers could each read the catalogue, and the one
// that read first could write last - an index missing the other's demo, with
// nothing wrong in the database to show for it.
//
// It refuses to drop a demo the published index lists unless that demo is
// named in unlisting. A catalogue that has lost rows - an empty database
// before the first import, DATABASE_URL pointed at the wrong one - would
// otherwise publish an index that hides every demo it does not know, and the
// Worker serves nothing the index does not list.
func (p *Publisher) Publish(ctx context.Context, unlisting ...string) (Change, error) {
	return p.publish(ctx, false, unlisting)
}

// Preview is Publish without writing anything.
func (p *Publisher) Preview(ctx context.Context, unlisting ...string) (Change, error) {
	return p.publish(ctx, true, unlisting)
}

func (p *Publisher) publish(ctx context.Context, dryRun bool, unlisting []string) (Change, error) {
	tx, err := p.DB.Begin(ctx)
	if err != nil {
		return Change{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('catalog.publish'))`); err != nil {
		return Change{}, err
	}
	rows, err := Ready(ctx, tx)
	if err != nil {
		return Change{}, err
	}
	pros, err := LoadPros(ctx, tx)
	if err != nil {
		return Change{}, err
	}
	index, err := Index(rows, pros)
	if err != nil {
		return Change{}, err
	}
	old, err := p.Store.Get(ctx, IndexKey)
	if errors.Is(err, store.ErrNotFound) {
		old, err = []byte(`{"demos":[]}`), nil
	}
	if err != nil {
		return Change{}, err
	}
	change, err := Diff(old, index)
	if err != nil {
		return Change{}, err
	}
	var lost []string
	for _, name := range change.Removed {
		if !slices.Contains(unlisting, name) {
			lost = append(lost, name)
		}
	}
	if len(lost) > 0 {
		return change, fmt.Errorf("index not written: it would drop %s, which the published index lists and the catalogue does not have. "+
			"Wrong DATABASE_URL, or the catalogue not imported yet (demo-catalog import); to take a demo off the site, demo-catalog unlist <name>",
			strings.Join(lost, ", "))
	}
	viewers, n, err := Viewers(ctx, tx)
	if err != nil {
		return Change{}, err
	}
	change.ProViewers = n
	if dryRun {
		return change, nil
	}
	// Both files are projections of the database, so a write that fails is
	// put right by publishing again, and the error says so to whoever ran it.
	if err := p.Store.Put(ctx, ViewersKey, viewers, "application/json"); err != nil {
		return Change{}, err
	}
	if err := p.Store.Put(ctx, IndexKey, index, "application/json"); err != nil {
		return Change{}, err
	}
	return change, tx.Commit(ctx)
}

// Viewers is the file at ViewersKey, generated from the grants now, and how
// many accounts it lets see the pros' demos.
func Viewers(ctx context.Context, q iam.Querier) ([]byte, int, error) {
	pros, err := iam.SteamHolders(ctx, q, iam.ViewPros)
	if err != nil {
		return nil, 0, err
	}
	b, err := json.MarshalIndent(map[string][]string{string(iam.ViewPros): pros}, "", "  ")
	return b, len(pros), err
}

// PublishViewers rewrites the Worker's list of who sees the pros' demos, and
// only that: after a site role is granted, revoked or changed, so the change
// reaches the site at once. It says how many accounts the list holds.
func (p *Publisher) PublishViewers(ctx context.Context) (int, error) {
	b, n, err := Viewers(ctx, p.DB)
	if err != nil {
		return 0, err
	}
	return n, p.Store.Put(ctx, ViewersKey, b, "application/json")
}

// Diff compares two index files entry by entry, ignoring key order and
// formatting, so it reports what a viewer would see change.
func Diff(old, new []byte) (Change, error) {
	a, aPros, err := entriesByName(old)
	if err != nil {
		return Change{}, fmt.Errorf("old index: %w", err)
	}
	b, bPros, err := entriesByName(new)
	if err != nil {
		return Change{}, fmt.Errorf("new index: %w", err)
	}
	c := Change{Total: len(b), Pros: len(bPros), ProsChanged: !reflect.DeepEqual(aPros, bPros)}
	for name, e := range b {
		if prev, ok := a[name]; !ok {
			c.Added = append(c.Added, name)
		} else if !reflect.DeepEqual(prev, e) {
			c.Changed = append(c.Changed, name)
		}
	}
	for name := range a {
		if _, ok := b[name]; !ok {
			c.Removed = append(c.Removed, name)
		}
	}
	slices.Sort(c.Added)
	slices.Sort(c.Changed)
	slices.Sort(c.Removed)
	return c, nil
}

// entriesByName is an index's demos by name, and its pro catalogue - empty,
// not missing, for an index written before the catalogue went in it.
func entriesByName(index []byte) (map[string]map[string]any, []any, error) {
	var doc struct {
		Demos []map[string]any `json:"demos"`
		Pros  []any            `json:"pros"`
	}
	if err := json.Unmarshal(index, &doc); err != nil {
		return nil, nil, err
	}
	out := map[string]map[string]any{}
	for _, e := range doc.Demos {
		name, _ := e["name"].(string)
		out[name] = e
	}
	if doc.Pros == nil {
		doc.Pros = []any{}
	}
	return out, doc.Pros, nil
}
