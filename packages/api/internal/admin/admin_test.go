package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/api/internal/auth"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/api/internal/telemetry"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/catalog"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/iam"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/store"
)

func TestChanges(t *testing.T) {
	a := catalog.Demo{Name: "x", Visibility: "private", Kind: "pug"}
	b := a
	b.Visibility, b.Sample = "public", true
	got := Changes(a, b)
	if len(got) != 2 || got["visibility"] != [2]any{"private", "public"} || got["sample"] != [2]any{false, true} {
		t.Fatalf("%v", got)
	}
}

type fakeBucket struct{ keys map[string]string }

func (f *fakeBucket) Exists(_ context.Context, key string) (bool, error) {
	_, ok := f.keys[key]
	return ok, nil
}

func (f *fakeBucket) Get(_ context.Context, key string) ([]byte, error) {
	v, ok := f.keys[key]
	if !ok {
		return nil, store.ErrNotFound
	}
	return []byte(v), nil
}

type fakePublisher struct{ n, viewers int }

func (f *fakePublisher) Publish(context.Context, ...string) (catalog.Change, error) {
	f.n++
	return catalog.Change{}, nil
}

func (f *fakePublisher) PublishViewers(context.Context) (int, error) {
	f.viewers++
	return 0, nil
}

// Admin accounts are emails; the people using the site are Steam accounts.
// The tests keep them apart the way the system does.
const (
	owner    = "owner@example.com"
	observer = "observer@example.com"
	stranger = "stranger@example.com"
	player   = "76561198230376396"
	watcher  = "76561198000000005"
	friend   = "76561198000000006"
)

const origin = "https://admin.example"

// asHeader stands in for the Cloudflare Access token: Identify is the seam,
// and cfaccess has its own tests.
const asHeader = "X-Test-As"

// Against a migrated THROWAWAY database (TEST_DATABASE_URL): it deletes
// demos, jobs, workers, people, roles, the pros and telemetry.
func setup(t *testing.T) (*pgxpool.Pool, http.Handler, *fakeBucket, *fakePublisher) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL to a migrated throwaway database")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	for _, q := range []string{
		`DELETE FROM jobs`, `DELETE FROM demos`, `DELETE FROM workers`, `DELETE FROM site_members`, `DELETE FROM admins`,
		`DELETE FROM roles WHERE NOT builtin`, `DELETE FROM audit_log`, `DELETE FROM events`, `DELETE FROM api_metrics`,
		`DELETE FROM users`, `DELETE FROM pros`,
		`INSERT INTO users (steamid, display_name) VALUES (` + player + `, 'the player'), (` + watcher + `, 'watcher')`,
	} {
		if _, err := db.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := iam.Sync(ctx, db); err != nil {
		t.Fatal(err)
	}
	for email, role := range map[string]string{owner: "owner", observer: "observer"} {
		if _, err := iam.GrantAdmin(ctx, db, iam.CommandLine, email, role, ""); err != nil {
			t.Fatal(err)
		}
	}
	bucket := &fakeBucket{keys: map[string]string{}}
	pub := &fakePublisher{}
	s := &Service{DB: db, Bucket: bucket, Publisher: pub, Origin: origin, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	s.Identify = func(r *http.Request) (string, error) {
		if as := r.Header.Get(asHeader); as != "" {
			return as, nil
		}
		return "", errors.New("no token")
	}
	mux := http.NewServeMux()
	s.Register(mux)
	return db, mux, bucket, pub
}

func call(t *testing.T, h http.Handler, as, method, path, body string) (int, map[string]any) {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	if method != http.MethodGet {
		r.Header.Set("Content-Type", "application/json")
	}
	if as != "" {
		r.Header.Set(asHeader, as)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var out map[string]any
	if strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s %s: not JSON: %s", method, path, w.Body)
		}
	} else {
		out = map[string]any{"text": w.Body.String()}
	}
	return w.Code, out
}

func TestEveryReadAnswers(t *testing.T) {
	db, h, _, _ := setup(t)
	ctx := context.Background()
	// Something in every table the reads look at.
	for _, q := range []string{
		`INSERT INTO demos (id, name, sha256, uploaded_by, owner, original_filename, size_bytes, status, summary)
		 VALUES ('00000000-0000-0000-0000-000000000001', 'nukepug', repeat('a', 64), ` + player + `, ` + player + `, 'nukepug.dem', 1000, 'ready', '{"map":"de_nuke","rounds":24}')`,
		`INSERT INTO jobs (demo_id, state, attempts, started_at, finished_at, steps, created_at)
		 VALUES ('00000000-0000-0000-0000-000000000001', 'done', 1, now() - interval '20 seconds', now(), '{"download": 4000, "process": 11000}', now() - interval '1 minute')`,
		`INSERT INTO workers (name, version, started_at, seen_at) VALUES ('desktop', 'abc123', now() - interval '1 hour', now())`,
		`INSERT INTO events (kind, visitor, steamid, view, demo, referrer, device) VALUES
		 ('view', gen_random_uuid(), ` + player + `, 'viewer', 'nukepug', 'www.reddit.com', 'desktop'),
		 ('view', gen_random_uuid(), NULL, 'home', NULL, NULL, 'mobile')`,
		`INSERT INTO events (kind, visitor, view, detail) VALUES ('error', gen_random_uuid(), 'viewer', 'TypeError: x is undefined')`,
	} {
		if _, err := db.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	rec := &telemetry.Recorder{DB: db}
	rec.Observe(time.Now(), "GET /me", 200, 12*time.Millisecond)
	rec.Observe(time.Now(), "GET /me", 500, 900*time.Millisecond)
	if err := rec.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	// Flushing the same minute again adds into the row.
	rec.Observe(time.Now(), "GET /me", 200, 30*time.Millisecond)
	if err := rec.Flush(ctx); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{
		"/admin/overview", "/admin/usage?days=7&tz=America/Los_Angeles", "/admin/usage?tz=Not/AZone",
		"/admin/people", "/admin/runner?tz=America/Los_Angeles", "/admin/telemetry?hours=48",
		"/admin/demos", "/admin/access", "/admin/audit",
	} {
		code, body := call(t, h, observer, "GET", path, "")
		if code != 200 {
			t.Errorf("%s: %d %v", path, code, body)
		}
	}

	_, o := call(t, h, observer, "GET", "/admin/overview", "")
	if o["views7d"] != float64(2) || o["visitors7d"] != float64(2) || o["workersOnline"] != float64(1) ||
		o["requests24h"] != float64(3) || o["serverErrors24h"] != float64(1) || o["clientErrors24h"] != float64(1) {
		t.Errorf("overview: %v", o)
	}
	_, u := call(t, h, observer, "GET", "/admin/usage?days=7&tz=America/Los_Angeles", "")
	if days := u["days"].([]any); len(days) != 7 {
		t.Errorf("usage: %d days", len(days))
	}
	if refs := u["referrers"].([]any); len(refs) != 1 {
		t.Errorf("referrers: %v", refs)
	}
	_, rn := call(t, h, observer, "GET", "/admin/runner", "")
	if rn["runP50ms"].(float64) < 19000 || len(rn["steps"].([]any)) != 2 || len(rn["jobs"].([]any)) != 1 {
		t.Errorf("runner: %v", rn)
	}
	_, tm := call(t, h, observer, "GET", "/admin/telemetry?hours=48", "")
	routes := tm["routes"].([]any)
	if len(routes) != 1 || routes[0].(map[string]any)["count"] != float64(3) || routes[0].(map[string]any)["p95Ms"] != float64(900) {
		t.Errorf("telemetry routes: %v", routes)
	}
	if len(tm["series"].([]any)) != 48 {
		t.Errorf("telemetry: %d hours, want 48", len(tm["series"].([]any)))
	}
	_, p := call(t, h, observer, "GET", "/admin/people", "")
	people := p["people"].([]any)
	if len(people) != 2 || people[0].(map[string]any)["steamid"] != player {
		t.Errorf("people (the owner was active most recently): %v", people)
	}
	_, d := call(t, h, observer, "GET", "/admin/demos", "")
	demo := d["demos"].([]any)[0].(map[string]any)
	if demo["map"] != "de_nuke" || demo["rounds"] != float64(24) || demo["views30d"] != float64(1) {
		t.Errorf("demos: %v", demo)
	}
}

func TestGuard(t *testing.T) {
	_, h, _, _ := setup(t)
	if code, _ := call(t, h, "", "GET", "/admin/overview", ""); code != 401 {
		t.Errorf("signed out: %d", code)
	}
	if code, body := call(t, h, stranger, "GET", "/admin/overview", ""); code != 403 || !strings.Contains(body["error"].(string), "demo-catalog grant "+stranger) {
		t.Errorf("no role: %d %v", code, body)
	}
	if code, body := call(t, h, observer, "POST", "/admin/members", `{"account":"`+friend+`","role":"uploader"}`); code != 403 {
		t.Errorf("an observer granted a role: %d %v", code, body)
	}

	send := func(r *http.Request) int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	// A change that is not JSON is refused before it is looked at.
	r := httptest.NewRequest("POST", "/admin/members", strings.NewReader("account="+friend))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set(asHeader, owner)
	if code := send(r); code != http.StatusUnsupportedMediaType {
		t.Errorf("a form post: %d", code)
	}
	// Nor from a page on another origin - the public site included.
	r = httptest.NewRequest("GET", "/admin/access", nil)
	r.Header.Set("Origin", "https://site.example")
	r.Header.Set(asHeader, owner)
	if code := send(r); code != 403 {
		t.Errorf("a call from the public site: %d", code)
	}
	// Being signed in to the site is nothing here.
	r = httptest.NewRequest("GET", "/admin/overview", nil)
	r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: auth.Encode([]byte("0123456789abcdef0123456789abcdef"), auth.Session{SteamID: 76561198230376396, Expires: time.Now().Add(time.Hour)})})
	if code := send(r); code != 401 {
		t.Errorf("a site session opened the dashboard: %d", code)
	}

	// Without Access set up the dashboard is off, not open.
	off := &Service{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	mux := http.NewServeMux()
	off.Register(mux)
	if code, _ := call(t, mux, owner, "GET", "/admin/overview", ""); code != 503 {
		t.Errorf("with no Identify: %d", code)
	}
}

func TestAccessChanges(t *testing.T) {
	db, h, _, pub := setup(t)
	ctx := context.Background()

	// A Steam account, for the site.
	code, body := call(t, h, owner, "POST", "/admin/members",
		`{"account":"https://steamcommunity.com/profiles/`+friend+`/","role":"uploader","note":"a friend"}`)
	if code != 200 || body["added"] != true || body["steamid"] != friend {
		t.Fatalf("grant: %d %v", code, body)
	}
	if ok, _ := iam.CanSteam(ctx, db, 76561198000000006, iam.UploadDemos); !ok {
		t.Fatal("granted, but cannot upload")
	}
	if code, body := call(t, h, owner, "POST", "/admin/members", `{"account":"someone","role":"uploader"}`); code != 400 {
		t.Errorf("a custom URL without a Steam key: %d %v", code, body)
	}
	if code, body := call(t, h, owner, "POST", "/admin/members", `{"account":"`+friend+`","role":"observer"}`); code != 400 {
		t.Errorf("a Steam account was given an admin role: %d %v", code, body)
	}

	// An admin account, for the dashboard.
	if code, body := call(t, h, owner, "POST", "/admin/admins", `{"account":"New@Example.com","role":"observer","note":"ops"}`); code != 200 || body["added"] != true {
		t.Fatalf("add an admin: %d %v", code, body)
	}
	if code, body := call(t, h, "new@example.com", "GET", "/admin/me", ""); code != 200 || body["email"] != "new@example.com" {
		t.Errorf("the new admin: %d %v", code, body)
	}
	if code, body := call(t, h, owner, "POST", "/admin/admins", `{"account":"new@example.com","role":"uploader"}`); code != 400 {
		t.Errorf("an email was made an uploader: %d %v", code, body)
	}
	if code, _ := call(t, h, observer, "POST", "/admin/admins", `{"account":"x@example.com","role":"observer"}`); code != 403 {
		t.Errorf("an observer added an admin: %d", code)
	}
	if code, _ := call(t, h, owner, "DELETE", "/admin/admins/"+owner+"/owner", ""); code != 409 {
		t.Errorf("removed the last owner: %d", code)
	}
	if code, body := call(t, h, owner, "DELETE", "/admin/admins/new@example.com/observer", ""); code != 200 || body["removed"] != true {
		t.Errorf("remove an admin: %d %v", code, body)
	}
	if code, _ := call(t, h, "new@example.com", "GET", "/admin/me", ""); code != 403 {
		t.Errorf("a removed admin still opens the dashboard: %d", code)
	}

	if code, body := call(t, h, owner, "POST", "/admin/roles", `{"name":"curator","scope":"admin","description":"x","permissions":["demos.manage","dashboard.view"]}`); code != 201 {
		t.Fatalf("create role: %d %v", code, body)
	}
	if code, body := call(t, h, owner, "POST", "/admin/roles", `{"name":"mixed","scope":"admin","permissions":["demos.upload"]}`); code != 400 {
		t.Errorf("an admin role with a site permission: %d %v", code, body)
	}
	if code, _ := call(t, h, owner, "PUT", "/admin/roles/curator", `{"description":"y","permissions":["dashboard.view"]}`); code != 200 {
		t.Errorf("update role: %d", code)
	}
	if code, _ := call(t, h, owner, "PUT", "/admin/roles/owner", `{"permissions":[]}`); code != 403 {
		t.Errorf("edited a built-in role: %d", code)
	}
	if code, _ := call(t, h, owner, "DELETE", "/admin/roles/curator", ""); code != 200 {
		t.Errorf("delete role: %d", code)
	}
	// The Worker's access list follows every site role change: here a grant,
	// a role created, changed and deleted, and (below) a revoke.
	if pub.viewers < 4 {
		t.Errorf("the access list was rewritten %d times", pub.viewers)
	}
	before := pub.viewers
	if code, body := call(t, h, owner, "DELETE", "/admin/members/"+friend+"/uploader", ""); code != 200 || body["removed"] != true || pub.viewers != before+1 {
		t.Errorf("revoke: %d %v, access list rewritten %d times", code, body, pub.viewers-before)
	}

	_, a := call(t, h, observer, "GET", "/admin/access", "")
	if g := a["you"].(map[string]any)["grantable"].([]any); len(g) != 0 {
		t.Errorf("an observer may grant %v", g)
	}
	_, a = call(t, h, owner, "GET", "/admin/access", "")
	if g := a["you"].(map[string]any)["grantable"].([]any); len(g) != 5 { // the five built-in roles
		t.Errorf("an owner may grant %v", g)
	}
	if n := len(a["admins"].([]any)); n != 2 {
		t.Errorf("%d admin accounts listed, want the owner and the observer", n)
	}
	_, log := call(t, h, observer, "GET", "/admin/audit", "")
	entries := log["entries"].([]any)
	if len(entries) < 6 || entries[0].(map[string]any)["action"] != "member.revoke" || entries[0].(map[string]any)["actor"] != owner {
		t.Errorf("audit: %v", entries)
	}
}

func TestRetryAndDemoEdit(t *testing.T) {
	db, h, bucket, pub := setup(t)
	ctx := context.Background()
	const demoID = "00000000-0000-0000-0000-000000000002"
	var job int64
	for _, q := range []string{
		`INSERT INTO demos (id, name, sha256, uploaded_by, owner, size_bytes, status) VALUES ('` + demoID + `', 'mirage', repeat('b', 64), ` + player + `, ` + player + `, 10, 'failed')`,
	} {
		if _, err := db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.QueryRow(ctx, `INSERT INTO jobs (demo_id, state, attempts, last_error) VALUES ($1, 'failed', 3, 'boom') RETURNING id`, demoID).Scan(&job); err != nil {
		t.Fatal(err)
	}
	path := "/admin/jobs/" + itoa(job)

	if code, body := call(t, h, observer, "POST", path+"/retry", ""); code != 403 {
		t.Errorf("an observer retried: %d %v", code, body)
	}
	if code, body := call(t, h, owner, "POST", path+"/retry", ""); code != 409 || !strings.Contains(body["error"].(string), "uploaded again") {
		t.Errorf("retried with the upload gone: %d %v", code, body)
	}
	bucket.keys[store.IncomingKey(demoID)] = "x"
	bucket.keys[store.JobLogKey(job, 3)] = "line one\nfailed: boom\n"
	if code, body := call(t, h, owner, "POST", path+"/retry", ""); code != 200 {
		t.Fatalf("retry: %d %v", code, body)
	}
	var state, status string
	var attempts int
	if err := db.QueryRow(ctx, `SELECT j.state::text, j.attempts, d.status::text FROM jobs j JOIN demos d ON d.id = j.demo_id WHERE j.id = $1`, job).
		Scan(&state, &attempts, &status); err != nil {
		t.Fatal(err)
	}
	if state != "queued" || attempts != 0 || status != "queued" {
		t.Errorf("after retry: job %s attempts %d demo %s", state, attempts, status)
	}
	if code, _ := call(t, h, owner, "POST", path+"/retry", ""); code != 409 {
		t.Errorf("retried a queued job: %d", code)
	}
	if code, body := call(t, h, observer, "GET", path+"/log?attempt=3", ""); code != 200 || !strings.Contains(body["text"].(string), "boom") {
		t.Errorf("log: %d %v", code, body)
	}

	if code, body := call(t, h, owner, "PATCH", "/admin/demos/mirage", `{"visibility":"public","kind":"pug"}`); code != 200 || body["changed"] != true || pub.n != 1 {
		t.Fatalf("edit: %d %v (published %d)", code, body, pub.n)
	}
	if code, body := call(t, h, owner, "PATCH", "/admin/demos/mirage", `{"sample":true,"visibility":"private"}`); code != 400 {
		t.Errorf("a private sample: %d %v", code, body)
	}
	if code, _ := call(t, h, owner, "PATCH", "/admin/demos/nope", `{"kind":"pug"}`); code != 404 {
		t.Errorf("a missing demo: %d", code)
	}
	if code, body := call(t, h, owner, "PATCH", "/admin/demos/mirage", `{"kind":"pug"}`); code != 200 || body["changed"] != false || pub.n != 1 {
		t.Errorf("no change still published: %d %v %d", code, body, pub.n)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
