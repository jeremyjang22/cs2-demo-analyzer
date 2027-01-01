package uploads

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/catalog"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/iam"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/store"
)

func TestNameFor(t *testing.T) {
	for in, want := range map[string]string{
		"nukepug.dem": "nukepug",
		"1-604132bd-e063-4e28-acfa-c2b4dc1d670c-1-1.dem.zst": "1-604132bd-e063-4e28-acfa-c2b4dc1d670c-1-1",
		`C:\demos\Mirage Final (1).DEM`:                      "Mirage-Final-1",
		"../../etc/passwd.dem":                               "passwd",
		"---.dem":                                            "demo",
		"заставка.dem":                                       "demo",
		"notes.txt":                                          "",
		"x.dem.gz":                                           "",
	} {
		if got := NameFor(in); got != want {
			t.Errorf("NameFor(%q) = %q, want %q", in, got, want)
		}
	}
	if got := NameFor(strings.Repeat("a", 300) + ".dem"); len(got) != 100 {
		t.Errorf("long name kept %d characters", len(got))
	}
}

func TestCheck(t *testing.T) {
	c := Config{MaxBytes: 1 << 30}
	sha := strings.Repeat("ab", 32)
	if err := c.Check(Request{"a.dem", 100, sha}); err != nil {
		t.Errorf("good request: %v", err)
	}
	for name, r := range map[string]Request{
		"not a demo": {"a.zip", 100, sha},
		"empty":      {"a.dem", 0, sha},
		"too big":    {"a.dem", 2 << 30, sha},
		"bad hash":   {"a.dem", 100, strings.ToUpper(sha)},
	} {
		if c.Check(r) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	var e *Error
	if err := c.Check(Request{"a.dem", 2 << 30, sha}); !errors.As(err, &e) || e.Status != http.StatusRequestEntityTooLarge {
		t.Errorf("too big: %v", err)
	}
}

// fakeStorage is a bucket in a map: PresignPut "uploads" nothing, and the
// test puts objects in directly, as a browser's PUT would.
type fakeStorage struct{ objects map[string]int64 }

func (f *fakeStorage) PresignPut(_ context.Context, key string, size int64, _ time.Duration) (string, error) {
	return "https://r2.example/" + key, nil
}

func (f *fakeStorage) Size(_ context.Context, key string) (int64, error) {
	if n, ok := f.objects[key]; ok {
		return n, nil
	}
	return 0, store.ErrNotFound
}

const (
	me    = uint64(76561198230376396)
	other = uint64(76561198000000001)
)

// Against a migrated THROWAWAY database (TEST_DATABASE_URL): it deletes
// every demo.
func TestUploadFlow(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL to a migrated throwaway database")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`DELETE FROM demos`,
		`DELETE FROM site_members`,
		`INSERT INTO users (steamid, display_name) VALUES (76561198230376396, 'me'), (76561198000000001, 'other') ON CONFLICT DO NOTHING`,
		`INSERT INTO roles (name, scope, permissions, builtin) VALUES ('uploader', 'site', '{demos.upload}', true) ON CONFLICT DO NOTHING`,
		`INSERT INTO site_members (steamid, role) VALUES (76561198230376396, 'uploader'), (76561198000000001, 'uploader')`,
	} {
		if _, err := db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	bucket := &fakeStorage{objects: map[string]int64{}}
	s := &Service{DB: db, Store: bucket, Cfg: Config{
		MaxBytes: 1 << 30, DailyLimit: 3, URLTTL: time.Hour,
	}}
	status := func(err error) int {
		var e *Error
		if errors.As(err, &e) {
			return e.Status
		}
		return 0
	}
	sha := func(c string) string { return strings.Repeat(c, 64) }

	// Not on the list.
	if _, err := s.Start(ctx, 76561198999999999, Request{"x.dem", 10, sha("0")}); status(err) != http.StatusForbidden {
		t.Errorf("stranger: %v", err)
	}

	tk, err := s.Start(ctx, me, Request{"nukepug.dem", 1000, sha("a")})
	if err != nil {
		t.Fatal(err)
	}
	if tk.Duplicate || tk.URL != "https://r2.example/incoming/"+tk.Upload.ID || tk.Upload.Name != "nukepug" || tk.Upload.Status != "uploading" {
		t.Fatalf("ticket = %+v", tk)
	}

	// Asking again for the same unfinished upload resumes it.
	again, err := s.Start(ctx, me, Request{"nukepug.dem", 1000, sha("a")})
	if err != nil || again.Upload.ID != tk.Upload.ID || again.URL == "" {
		t.Errorf("resume: %+v, %v", again, err)
	}

	// Complete before the file arrives, then with the wrong size, then right.
	if _, err := s.Complete(ctx, Uploader{SteamID: me}, tk.Upload.ID); status(err) != http.StatusConflict {
		t.Errorf("not arrived: %v", err)
	}
	bucket.objects[store.IncomingKey(tk.Upload.ID)] = 999
	if _, err := s.Complete(ctx, Uploader{SteamID: me}, tk.Upload.ID); status(err) != http.StatusConflict {
		t.Errorf("short: %v", err)
	}
	if _, err := s.Complete(ctx, Uploader{SteamID: other}, tk.Upload.ID); status(err) != http.StatusNotFound {
		t.Errorf("someone else's upload: %v", err)
	}
	bucket.objects[store.IncomingKey(tk.Upload.ID)] = 1000
	u, err := s.Complete(ctx, Uploader{SteamID: me}, tk.Upload.ID)
	if err != nil || u.Status != "queued" {
		t.Fatalf("complete: %+v, %v", u, err)
	}
	if u, err := s.Complete(ctx, Uploader{SteamID: me}, tk.Upload.ID); err != nil || u.Status != "queued" {
		t.Errorf("second complete: %+v, %v", u, err)
	}
	var jobs int
	db.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE demo_id = $1::uuid AND state = 'queued'`, tk.Upload.ID).Scan(&jobs)
	if jobs != 1 {
		t.Errorf("%d queued jobs, want 1", jobs)
	}
	var owner int64
	var visibility string
	db.QueryRow(ctx, `SELECT owner, visibility::text FROM demos WHERE id = $1::uuid`, tk.Upload.ID).Scan(&owner, &visibility)
	if uint64(owner) != me || visibility != "private" {
		t.Errorf("owner %d, visibility %s: an upload is private to its uploader", owner, visibility)
	}

	// The same file from anyone is the same demo.
	dup, err := s.Start(ctx, other, Request{"renamed.dem", 1000, sha("a")})
	if err != nil || !dup.Duplicate || dup.URL != "" || dup.Upload.Name != "nukepug" {
		t.Errorf("duplicate: %+v, %v", dup, err)
	}

	// A taken name gets the next one.
	tk2, err := s.Start(ctx, me, Request{"nukepug.dem", 50, sha("b")})
	if err != nil || tk2.Upload.Name != "nukepug-2" {
		t.Errorf("second nukepug: %+v, %v", tk2, err)
	}

	// Three in a day is the limit here.
	if _, err := s.Start(ctx, me, Request{"third.dem", 50, sha("c")}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Start(ctx, me, Request{"fourth.dem", 50, sha("d")}); status(err) != http.StatusTooManyRequests {
		t.Errorf("over quota: %v", err)
	}

	list, err := s.List(ctx, Uploader{SteamID: me})
	if err != nil || len(list) != 3 || list[0].Name != "third" {
		t.Errorf("list: %+v, %v", list, err)
	}

	// Processing is online while a worker has reported in lately.
	db.Exec(ctx, `DELETE FROM workers`)
	if on, err := s.Online(ctx); err != nil || on {
		t.Errorf("no workers: online=%v, %v", on, err)
	}
	db.Exec(ctx, `INSERT INTO workers (name, version, started_at, seen_at) VALUES ('pc', 'v', now(), now() - interval '10 minutes')`)
	if on, _ := s.Online(ctx); on {
		t.Error("a worker silent for ten minutes counts as online")
	}
	db.Exec(ctx, `UPDATE workers SET seen_at = now() - interval '20 seconds'`)
	if on, _ := s.Online(ctx); !on {
		t.Error("a worker seen 20s ago counts as offline")
	}

	// No bucket configured: nobody uploads, and it says why.
	off := &Service{DB: db, Cfg: s.Cfg}
	if ok, _ := off.Allowed(ctx, me); ok {
		t.Error("allowed without storage")
	}
	if _, err := off.Start(ctx, me, Request{"x.dem", 1, sha("e")}); status(err) != http.StatusServiceUnavailable {
		t.Errorf("unconfigured: %v", err)
	}
}

func TestCheckDeclared(t *testing.T) {
	for name, d := range map[string]catalog.Demo{
		"pros":            {Visibility: "pros", Kind: "pug"},
		"public, dated":   {Visibility: "public", Kind: "match", Date: "2026-12-30", Event: "BLAST"},
		"private + owner": {Visibility: "private", Owner: "76561198230376396"},
	} {
		if err := CheckDeclared(d); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, d := range map[string]catalog.Demo{
		"nobody can open it": {Visibility: "private"},
		"link, no owner":     {Visibility: "link"},
		"unknown visibility": {Visibility: "friends"},
		"unknown kind":       {Visibility: "pros", Kind: "scrim"},
		"bad date":           {Visibility: "pros", Date: "2026-13-01"},
		"bad owner":          {Visibility: "private", Owner: "me"},
	} {
		var e *Error
		if err := CheckDeclared(d); !errors.As(err, &e) || e.Status != http.StatusBadRequest {
			t.Errorf("%s: %v, want a 400", name, err)
		}
	}
}

// An admin uploading a pro's game: declared at the start, owned by nobody,
// audited with its row, and theirs alone to complete. Against a migrated
// THROWAWAY database (TEST_DATABASE_URL): it deletes every demo.
func TestAdminUploads(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL to a migrated throwaway database")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const admin = "pros@example.com"
	for _, q := range []string{
		`DELETE FROM demos`,
		`DELETE FROM audit_log WHERE action = 'demo.upload'`,
		`INSERT INTO users (steamid, display_name) VALUES (76561198230376396, 'me') ON CONFLICT DO NOTHING`,
		`INSERT INTO admins (email) VALUES ('pros@example.com') ON CONFLICT DO NOTHING`,
	} {
		if _, err := db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	bucket := &fakeStorage{objects: map[string]int64{}}
	s := &Service{DB: db, Store: bucket, Cfg: Config{MaxBytes: 1 << 30, DailyLimit: 3, URLTTL: time.Hour}}
	sha := func(c string) string { return strings.Repeat(c, 64) }
	by := Uploader{Admin: admin}
	audited := 0
	audit := func(ctx context.Context, q iam.Querier, u Upload) error {
		audited++
		return iam.Audit(ctx, q, iam.Actor{Email: admin}, "demo.upload", u.Name, map[string]any{"visibility": u.Visibility})
	}
	status := func(err error) int {
		var e *Error
		if errors.As(err, &e) {
			return e.Status
		}
		return 0
	}

	pro := catalog.Demo{Visibility: "pros", Kind: "pug", Date: "2026-12-30", Sample: true}
	tk, err := s.StartDeclared(ctx, admin, Request{"m0nesy-pug.dem.zst", 500, sha("1")}, pro, audit)
	if err != nil || tk.Duplicate || tk.URL == "" || tk.Upload.Name != "m0nesy-pug" {
		t.Fatalf("start: %+v, %v", tk, err)
	}
	if tk.Upload.Visibility != "pros" || tk.Upload.Kind != "pug" || tk.Upload.Date != "2026-12-30" || audited != 1 {
		t.Errorf("declared as %+v, audited %d times", tk.Upload, audited)
	}
	var steam *int64
	var owner *int64
	var byAdmin *string
	var sample bool
	db.QueryRow(ctx, `SELECT uploaded_by, uploaded_by_admin, owner, sample FROM demos WHERE id = $1::uuid`, tk.Upload.ID).
		Scan(&steam, &byAdmin, &owner, &sample)
	if steam != nil || byAdmin == nil || *byAdmin != admin || owner != nil || sample {
		t.Errorf("row: uploaded_by %v, uploaded_by_admin %v, owner %v, sample %v: want the admin, nobody's, no sample", steam, byAdmin, owner, sample)
	}
	var entries int
	db.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'demo.upload' AND target = 'm0nesy-pug' AND actor = $1`, admin).Scan(&entries)
	if entries != 1 {
		t.Errorf("%d audit entries, want 1", entries)
	}

	// Only the admin who started it completes it.
	bucket.objects[store.IncomingKey(tk.Upload.ID)] = 500
	if _, err := s.Complete(ctx, Uploader{SteamID: me}, tk.Upload.ID); status(err) != http.StatusNotFound {
		t.Errorf("a site account completed an admin's upload: %v", err)
	}
	if _, err := s.Complete(ctx, Uploader{Admin: "else@example.com"}, tk.Upload.ID); status(err) != http.StatusNotFound {
		t.Errorf("another admin completed it: %v", err)
	}
	if u, err := s.Complete(ctx, by, tk.Upload.ID); err != nil || u.Status != "queued" {
		t.Errorf("complete: %+v, %v", u, err)
	}
	if list, err := s.List(ctx, by); err != nil || len(list) != 1 || list[0].Visibility != "pros" {
		t.Errorf("list: %+v, %v", list, err)
	}
	if list, _ := s.List(ctx, Uploader{SteamID: me}); len(list) != 0 {
		t.Errorf("the admin's upload is in a site account's list: %+v", list)
	}

	// A file already uploaded is the demo it already is, whoever sends it
	// and whatever they declare: an admin does not re-declare someone's
	// private game by uploading it again.
	if _, err := db.Exec(ctx, `INSERT INTO demos (name, sha256, uploaded_by, owner) VALUES ('mine', $1, $2, $2)`, sha("2"), int64(me)); err != nil {
		t.Fatal(err)
	}
	dup, err := s.StartDeclared(ctx, admin, Request{"mine.dem", 10, sha("2")}, pro, audit)
	if err != nil || !dup.Duplicate || dup.URL != "" || dup.Upload.Name != "mine" || dup.Upload.Visibility != "private" || audited != 1 {
		t.Errorf("duplicate: %+v, %v (audited %d)", dup, err, audited)
	}

	// A declaration nobody could open is refused before anything is made.
	if _, err := s.StartDeclared(ctx, admin, Request{"x.dem", 10, sha("3")}, catalog.Demo{Visibility: "private"}, audit); status(err) != http.StatusBadRequest {
		t.Errorf("private with no owner: %v", err)
	}
	// A failed audit entry takes the row with it.
	failing := func(context.Context, iam.Querier, Upload) error { return errors.New("audit down") }
	if _, err := s.StartDeclared(ctx, admin, Request{"y.dem", 10, sha("4")}, pro, failing); err == nil {
		t.Error("started without its audit entry")
	}
	var left int
	db.QueryRow(ctx, `SELECT count(*) FROM demos WHERE sha256 = $1`, sha("4")).Scan(&left)
	if left != 0 {
		t.Error("the row outlived its failed audit entry")
	}
	// One upload, one uploader.
	if _, err := db.Exec(ctx, `UPDATE demos SET uploaded_by = $1 WHERE name = 'm0nesy-pug'`, int64(me)); err == nil {
		t.Error("a demo took both a Steam and an admin uploader")
	}
	// Without a bucket, it says so.
	off := &Service{DB: db, Cfg: s.Cfg}
	if _, err := off.StartDeclared(ctx, admin, Request{"z.dem", 1, sha("5")}, pro, audit); status(err) != http.StatusServiceUnavailable {
		t.Errorf("unconfigured: %v", err)
	}
}
