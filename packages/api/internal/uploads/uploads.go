// Package uploads takes a demo from a browser into the processing queue.
//
// The browser never sends the file through us. It asks for an upload (Start),
// gets a presigned URL good for one object of exactly the declared length for
// an hour, PUTs the file straight to R2, and says it is done (Complete), at
// which point the demo is queued for demo-worker. Cloudflare's free plan caps
// a request body at 100 MB and demos run to 670 MB, and relaying them through
// Northflank would pay for the bandwidth twice. docs/uploads.md has the flow.
//
// Two kinds of account upload. A Steam account with the uploader role does,
// through the site, and its demo is private to it until it says otherwise.
// An admin account with demos.add does, from the dashboard: a pro's game,
// which belongs to no site account, declared - visibility, kind, date - as the
// upload starts, so the worker publishes it as declared (catalog.Publisher.Put
// keeps a row's declaration). Both go through the same queue and worker.
//
// Everything here fails closed: not on the allowlist, too big, over the day's
// quota, a hash that is not a hash - refused, with a status a person can read.
package uploads

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/catalog"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/iam"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/store"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/worker"
)

// Storage is what uploads needs of the bucket: *store.Store, or a fake in
// tests.
type Storage interface {
	PresignPut(ctx context.Context, key string, size int64, expires time.Duration) (string, error)
	Size(ctx context.Context, key string) (int64, error)
}

// Config is the rules. Who may upload at all is not here but the
// demos.upload permission (packages/iam), so it changes without a restart.
type Config struct {
	MaxBytes int64
	// DailyLimit is uploads per uploader per rolling 24 hours.
	DailyLimit int
	// URLTTL is how long an upload URL stays good.
	URLTTL time.Duration
}

// Service is the upload endpoints' logic, without HTTP.
type Service struct {
	DB    *pgxpool.Pool
	Store Storage // nil when R2 is not configured: nobody can upload
	Cfg   Config
}

// Error is a refusal with the HTTP status it should be answered with.
type Error struct {
	Status int
	Msg    string
}

func (e *Error) Error() string { return e.Msg }

func refuse(status int, format string, args ...any) error {
	return &Error{Status: status, Msg: fmt.Sprintf(format, args...)}
}

// Request is what the browser declares before sending anything.
type Request struct {
	Filename string `json:"filename"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
}

// Upload is one of a person's uploads, as their status rows show it.
type Upload struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Status     string    `json:"status"` // uploading, queued, parsing, ready, failed
	Filename   string    `json:"filename"`
	Size       int64     `json:"size"`
	Error      string    `json:"error,omitempty"`
	CreatedAt  time.Time `json:"createdAt"`
	Visibility string    `json:"visibility"`
	Kind       string    `json:"kind,omitempty"`
	Date       string    `json:"date,omitempty"`
	// Every steamid in the roster, once processed: what the dashboard
	// matches against the pro catalogue to say whose page it lands on.
	IDs []string `json:"-"`
}

// Uploader is who an upload belongs to: a Steam account uploading through
// the site, or an admin account (an email) uploading from the dashboard.
// Exactly one is set, as the database insists (demos_one_uploader).
type Uploader struct {
	SteamID uint64
	Admin   string
}

// where is the SQL condition picking this uploader's demos (as d), using
// parameter $n, and its argument.
func (u Uploader) where(n int) (string, any) {
	if u.Admin != "" {
		return fmt.Sprintf("d.uploaded_by_admin = $%d", n), u.Admin
	}
	return fmt.Sprintf("d.uploaded_by = $%d", n), int64(u.SteamID)
}

// Ticket is the answer to Start: where to PUT the file, or - for a demo
// already known by its hash - the demo itself and no URL.
type Ticket struct {
	Upload    Upload     `json:"upload"`
	URL       string     `json:"url,omitempty"`
	Expires   *time.Time `json:"expires,omitempty"`
	Duplicate bool       `json:"duplicate"`
}

// Allowed reports whether steamid may upload at all, now: storage is
// configured and one of their roles holds demos.upload. An error is a
// refusal too.
func (s *Service) Allowed(ctx context.Context, steamid uint64) (bool, error) {
	if s.Store == nil {
		return false, nil
	}
	return iam.CanSteam(ctx, s.DB, steamid, iam.UploadDemos)
}

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Check is what is wrong with a request before anything is looked up.
func (c Config) Check(r Request) error {
	if NameFor(r.Filename) == "" {
		return refuse(http.StatusBadRequest, "%q is not a demo: upload a .dem or .dem.zst file", r.Filename)
	}
	if r.Size <= 0 {
		return refuse(http.StatusBadRequest, "the file is empty")
	}
	if r.Size > c.MaxBytes {
		return refuse(http.StatusRequestEntityTooLarge, "the file is %d MB; the limit is %d MB", r.Size>>20, c.MaxBytes>>20)
	}
	if !sha256Hex.MatchString(r.SHA256) {
		return refuse(http.StatusBadRequest, "sha256 must be 64 lowercase hex digits")
	}
	return nil
}

// NameFor is the name a demo uploaded as filename is published under, before
// making it unique: the file name without .dem or .dem.zst, with anything a
// URL or storage key would need escaped turned into '-'. "" for a file that
// is not a demo.
func NameFor(filename string) string {
	base := filename
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	lower := strings.ToLower(base)
	switch {
	case strings.HasSuffix(lower, ".dem.zst"):
		base = base[:len(base)-len(".dem.zst")]
	case strings.HasSuffix(lower, ".dem"):
		base = base[:len(base)-len(".dem")]
	default:
		return ""
	}
	var b strings.Builder
	dash := false
	for _, r := range base {
		ok := r < 128 && (r == '.' || r == '_' || r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
		if !ok || r == '-' {
			if !dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = true
			continue
		}
		b.WriteRune(r)
		dash = false
	}
	name := strings.TrimLeft(b.String(), "._-")
	if len(name) > 100 {
		name = name[:100]
	}
	name = strings.TrimRight(name, "._-")
	if name == "" {
		return "demo"
	}
	return name
}

// candidate is the i-th name tried for base: base, base-2, base-3...
func candidate(base string, i int) string {
	if i == 1 {
		return base
	}
	return fmt.Sprintf("%s-%d", base, i)
}

const selectUpload = `
SELECT d.id::text, d.name, d.status::text, coalesce(d.original_filename, ''), coalesce(d.size_bytes, 0),
       coalesce(j.last_error, ''), d.created_at, d.visibility::text, coalesce(d.kind::text, ''),
       coalesce(d.played_on::text, ''), coalesce(d.summary->'ids', '[]'::jsonb)
FROM demos d
LEFT JOIN LATERAL (SELECT last_error FROM jobs WHERE demo_id = d.id ORDER BY id DESC LIMIT 1) j ON true`

func scanUpload(row pgx.Row) (Upload, error) {
	var u Upload
	err := row.Scan(&u.ID, &u.Name, &u.Status, &u.Filename, &u.Size, &u.Error, &u.CreatedAt,
		&u.Visibility, &u.Kind, &u.Date, &u.IDs)
	return u, err
}

// Start is a site account asking to upload: it needs demos.upload, and the
// demo is private to it until it says otherwise.
func (s *Service) Start(ctx context.Context, steamid uint64, r Request) (Ticket, error) {
	ok, err := s.Allowed(ctx, steamid)
	if err != nil {
		return Ticket{}, err
	}
	if !ok {
		if s.Store == nil {
			return Ticket{}, refuse(http.StatusServiceUnavailable, "uploads are not configured on this server")
		}
		return Ticket{}, refuse(http.StatusForbidden, "this account cannot upload demos yet")
	}
	mine := catalog.Demo{Visibility: "private", Owner: strconv.FormatUint(steamid, 10)}
	return s.start(ctx, Uploader{SteamID: steamid}, r, mine, nil)
}

// Audit writes the audit entry for an upload an admin started, in the same
// transaction as its row.
type Audit func(ctx context.Context, q iam.Querier, u Upload) error

// StartDeclared is an admin uploading from the dashboard, declaring the demo
// as d from the start: a pro's game belongs to no site account, so whose it
// is and who sees it cannot wait for someone to say so afterwards. The
// permission, demos.add, is the dashboard's guard's to check. A sample is not
// declared here: it is chosen among processed demos, on the Demos tab.
func (s *Service) StartDeclared(ctx context.Context, email string, r Request, d catalog.Demo, audit Audit) (Ticket, error) {
	if s.Store == nil {
		return Ticket{}, refuse(http.StatusServiceUnavailable, "uploads are not configured on this server")
	}
	if email == "" {
		return Ticket{}, refuse(http.StatusForbidden, "an upload from the dashboard needs a signed-in admin account")
	}
	d.Sample = false
	if err := CheckDeclared(d); err != nil {
		return Ticket{}, err
	}
	return s.start(ctx, Uploader{Admin: email}, r, d, audit)
}

// CheckDeclared is what is wrong with a declaration made at upload, before
// the demo has a name: catalog's rules, and an audience - a demo nobody can
// open is a mistake worth stopping before 600 MB is sent.
func CheckDeclared(d catalog.Demo) error {
	d.Name = "demo" // checked when the real one is chosen
	if p := d.Problems(); len(p) > 0 {
		return refuse(http.StatusBadRequest, "%s", p[0])
	}
	if w := d.Warning(); w != "" {
		return refuse(http.StatusBadRequest, "%s: give it an owner, or make it pros or public", w)
	}
	return nil
}

// start checks a request and hands out somewhere to put the file.
func (s *Service) start(ctx context.Context, by Uploader, r Request, d catalog.Demo, audit Audit) (Ticket, error) {
	if err := s.Cfg.Check(r); err != nil {
		return Ticket{}, err
	}

	// Known by its hash: parsed once ever. The same uploader's own
	// unfinished upload is handed a fresh URL instead, so an interrupted
	// transfer can be started again.
	known, knownBy, err := s.bySHA(ctx, r.SHA256)
	if err != nil {
		return Ticket{}, err
	}
	if known != nil {
		if known.Status == "uploading" && knownBy == by {
			return s.ticket(ctx, *known, r.Size)
		}
		return Ticket{Upload: *known, Duplicate: true}, nil
	}

	cond, arg := by.where(1)
	var recent int
	if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM demos d WHERE `+cond+` AND d.created_at > now() - interval '24 hours'`,
		arg).Scan(&recent); err != nil {
		return Ticket{}, err
	}
	if recent >= s.Cfg.DailyLimit {
		return Ticket{}, refuse(http.StatusTooManyRequests, "%d uploads in the last day is the limit; try again tomorrow", s.Cfg.DailyLimit)
	}

	base := NameFor(r.Filename)
	for i := 1; i <= 100; i++ {
		name := candidate(base, i)
		if catalog.CheckName(name) != nil {
			break
		}
		u, made, err := s.insert(ctx, by, name, r, d, audit)
		if err != nil {
			return Ticket{}, err
		}
		if made {
			return s.ticket(ctx, u, r.Size)
		}
		// Nothing was inserted: the name is taken - try the next - or a demo
		// with this hash arrived in the meantime, and that is the answer.
		if known, _, err := s.bySHA(ctx, r.SHA256); err != nil {
			return Ticket{}, err
		} else if known != nil {
			return Ticket{Upload: *known, Duplicate: true}, nil
		}
	}
	return Ticket{}, refuse(http.StatusConflict, "no free name for %q; rename the file", r.Filename)
}

// insert makes the demo's row under name, declared as d, and the audit entry
// with it, in one transaction. False, and no error, when the name or the hash
// is already taken.
func (s *Service) insert(ctx context.Context, by Uploader, name string, r Request, d catalog.Demo, audit Audit) (Upload, bool, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return Upload{}, false, err
	}
	defer tx.Rollback(ctx)

	var steam *int64
	var admin *string
	if by.Admin != "" {
		admin = &by.Admin
	} else {
		id := int64(by.SteamID)
		steam = &id
	}
	// ON CONFLICT covers both the name and the hash.
	var id string
	err = tx.QueryRow(ctx, `
INSERT INTO demos (name, sha256, uploaded_by, uploaded_by_admin, original_filename, size_bytes)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT DO NOTHING
RETURNING id::text`, name, r.SHA256, steam, admin, r.Filename, r.Size).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Upload{}, false, nil
	}
	if err != nil {
		return Upload{}, false, err
	}
	d.Name = name
	if err := catalog.Declare(ctx, tx, d); err != nil {
		return Upload{}, false, err
	}
	u, err := scanUpload(tx.QueryRow(ctx, selectUpload+` WHERE d.id::text = $1`, id))
	if err != nil {
		return Upload{}, false, err
	}
	if audit != nil {
		if err := audit(ctx, tx, u); err != nil {
			return Upload{}, false, err
		}
	}
	return u, true, tx.Commit(ctx)
}

func (s *Service) bySHA(ctx context.Context, sha string) (*Upload, Uploader, error) {
	var steam *int64
	var admin *string
	row := s.DB.QueryRow(ctx, `SELECT uploaded_by, uploaded_by_admin FROM demos WHERE sha256 = $1`, sha)
	if err := row.Scan(&steam, &admin); errors.Is(err, pgx.ErrNoRows) {
		return nil, Uploader{}, nil
	} else if err != nil {
		return nil, Uploader{}, err
	}
	u, err := scanUpload(s.DB.QueryRow(ctx, selectUpload+` WHERE d.sha256 = $1`, sha))
	if err != nil {
		return nil, Uploader{}, err
	}
	var by Uploader
	if steam != nil {
		by.SteamID = uint64(*steam)
	}
	if admin != nil {
		by.Admin = *admin
	}
	return &u, by, nil
}

func (s *Service) ticket(ctx context.Context, u Upload, size int64) (Ticket, error) {
	url, err := s.Store.PresignPut(ctx, store.IncomingKey(u.ID), size, s.Cfg.URLTTL)
	if err != nil {
		return Ticket{}, err
	}
	expires := time.Now().Add(s.Cfg.URLTTL).UTC().Truncate(time.Second)
	return Ticket{Upload: u, URL: url, Expires: &expires}, nil
}

// Complete is the browser saying the PUT finished. The file is checked to be
// there at the declared size, and the demo is queued. Saying so twice is
// harmless.
func (s *Service) Complete(ctx context.Context, by Uploader, id string) (Upload, error) {
	if s.Store == nil {
		return Upload{}, refuse(http.StatusServiceUnavailable, "uploads are not configured on this server")
	}
	cond, arg := by.where(2)
	u, err := scanUpload(s.DB.QueryRow(ctx, selectUpload+` WHERE d.id::text = $1 AND `+cond, id, arg))
	if errors.Is(err, pgx.ErrNoRows) {
		return Upload{}, refuse(http.StatusNotFound, "no such upload")
	}
	if err != nil {
		return Upload{}, err
	}
	if u.Status != "uploading" {
		return u, nil
	}

	size, err := s.Store.Size(ctx, store.IncomingKey(u.ID))
	if errors.Is(err, store.ErrNotFound) {
		return Upload{}, refuse(http.StatusConflict, "the file has not arrived; upload it again")
	}
	if err != nil {
		return Upload{}, err
	}
	if size != u.Size {
		return Upload{}, refuse(http.StatusConflict, "%d bytes arrived of the %d declared; upload it again", size, u.Size)
	}

	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return Upload{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE demos SET status = 'queued' WHERE id::text = $1 AND status = 'uploading'`, u.ID); err != nil {
		return Upload{}, err
	}
	// One live job per demo, by a partial unique index; a second Complete
	// racing this one inserts nothing.
	if _, err := tx.Exec(ctx, `INSERT INTO jobs (demo_id) VALUES ($1::uuid) ON CONFLICT DO NOTHING`, u.ID); err != nil {
		return Upload{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Upload{}, err
	}
	u.Status = "queued"
	return u, nil
}

// List is an uploader's most recent uploads, newest first.
func (s *Service) List(ctx context.Context, by Uploader) ([]Upload, error) {
	cond, arg := by.where(1)
	rows, err := s.DB.Query(ctx, selectUpload+` WHERE `+cond+` ORDER BY d.created_at DESC LIMIT 20`, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Upload{}
	for rows.Next() {
		u, err := scanUpload(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// Online reports whether any demo-worker has reported in within a lease's
// length - whether a queued upload will start shortly, or is waiting for a
// machine that is off. The site says which, so a demo stuck at "queued"
// overnight is explained rather than mysterious.
func (s *Service) Online(ctx context.Context) (bool, error) {
	var online bool
	err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM workers WHERE seen_at > now() - make_interval(secs => $1))`,
		worker.LeaseFor.Seconds()).Scan(&online)
	return online, err
}
