package admin

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/api/internal/uploads"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/iam"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/store"
)

// fakeUploadBucket is R2 as the upload service sees it: a presigned URL for
// anything, and whatever sizes the test says arrived.
type fakeUploadBucket struct{ sizes map[string]int64 }

func (f *fakeUploadBucket) PresignPut(_ context.Context, key string, _ int64, _ time.Duration) (string, error) {
	return "https://r2.example/" + key, nil
}

func (f *fakeUploadBucket) Size(_ context.Context, key string) (int64, error) {
	if n, ok := f.sizes[key]; ok {
		return n, nil
	}
	return 0, store.ErrNotFound
}

// A pro's game from the dashboard, end to end as far as the API goes: who
// may, what it is declared as, the audit entry, completing it, and - once a
// worker has processed it - whose pages it landed on.
func TestUploadFromTheDashboard(t *testing.T) {
	db, _, _, _ := setup(t) // the database, seeded; the service is built here
	ctx := context.Background()
	bucket := &fakeUploadBucket{sizes: map[string]int64{}}
	const pro = "76561198074762801"
	s := &Service{
		DB: db, Origin: origin, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Uploads: &uploads.Service{DB: db, Store: bucket, Cfg: uploads.Config{MaxBytes: 1 << 30, DailyLimit: 5, URLTTL: time.Hour}},
	}
	if _, err := db.Exec(ctx, `INSERT INTO pros (slug, name) VALUES ('m0nesy', 'm0NESY');
INSERT INTO pro_accounts (steamid, slug) VALUES (`+pro+`, 'm0nesy')`); err != nil {
		t.Fatal(err)
	}
	s.Identify = func(r *http.Request) (string, error) {
		if as := r.Header.Get(asHeader); as != "" {
			return as, nil
		}
		return "", errors.New("no token")
	}
	mux := http.NewServeMux()
	s.Register(mux)
	sha := strings.Repeat("c", 64)

	// Looking is not uploading.
	if code, _ := call(t, mux, observer, "GET", "/admin/uploads", ""); code != http.StatusForbidden {
		t.Errorf("an observer lists uploads: %d", code)
	}
	if code, _ := call(t, mux, observer, "POST", "/admin/uploads", `{"filename":"a.dem","size":10,"sha256":"`+sha+`"}`); code != http.StatusForbidden {
		t.Errorf("an observer uploads: %d", code)
	}
	// The built-in admin role may.
	for _, r := range iam.Builtins {
		if r.Name == "admin" && !iam.NewSet(r.Permissions...).Has(iam.AddDemos) {
			t.Error("the admin role cannot upload the pros' games")
		}
	}

	// A declaration nobody could open is refused before the file is sent.
	code, body := call(t, mux, owner, "POST", "/admin/uploads", `{"filename":"a.dem","size":10,"sha256":"`+sha+`","visibility":"private"}`)
	if code != http.StatusBadRequest || !strings.Contains(body["error"].(string), "nobody can open it") {
		t.Errorf("private with no owner: %d %v", code, body)
	}

	// Undeclared visibility is pros: what the box is for.
	code, body = call(t, mux, owner, "POST", "/admin/uploads",
		`{"filename":"m0nesy nuke.dem.zst","size":100,"sha256":"`+sha+`","kind":"pug","date":"2026-12-31","event":" FACEIT "}`)
	if code != http.StatusCreated || body["url"] == nil {
		t.Fatalf("start: %d %v", code, body)
	}
	up := body["upload"].(map[string]any)
	id := up["id"].(string)
	if up["name"] != "m0nesy-nuke" || up["visibility"] != "pros" || up["kind"] != "pug" || up["date"] != "2026-12-31" {
		t.Errorf("declared as %v", up)
	}
	var event string
	db.QueryRow(ctx, `SELECT event FROM demos WHERE id = $1::uuid`, id).Scan(&event)
	if event != "FACEIT" {
		t.Errorf("event %q, want it trimmed", event)
	}
	var actor, detail string
	db.QueryRow(ctx, `SELECT actor, detail::text FROM audit_log WHERE action = 'demo.upload' AND target = 'm0nesy-nuke'`).Scan(&actor, &detail)
	if actor != owner || !strings.Contains(detail, `"visibility": "pros"`) {
		t.Errorf("audit: %q %s", actor, detail)
	}

	// Completed by the admin who started it, once the file is there.
	if code, _ := call(t, mux, owner, "POST", "/admin/uploads/"+id+"/complete", ""); code != http.StatusConflict {
		t.Errorf("complete before the file arrived: %d", code)
	}
	bucket.sizes[store.IncomingKey(id)] = 100
	if code, body := call(t, mux, owner, "POST", "/admin/uploads/"+id+"/complete", ""); code != http.StatusOK || body["status"] != "queued" {
		t.Errorf("complete: %d %v", code, body)
	}

	// Processed - as a worker would leave it - it says whose page it is on.
	if _, err := db.Exec(ctx, `UPDATE demos SET status = 'ready', summary = $2 WHERE id = $1::uuid`,
		id, `{"ids": ["`+pro+`", "`+player+`"]}`); err != nil {
		t.Fatal(err)
	}
	code, body = call(t, mux, owner, "GET", "/admin/uploads", "")
	list, _ := body["uploads"].([]any)
	if code != http.StatusOK || body["configured"] != true || len(list) != 1 {
		t.Fatalf("list: %d %v", code, body)
	}
	if got := list[0].(map[string]any)["pros"]; len(got.([]any)) != 1 || got.([]any)[0] != "m0nesy" {
		t.Errorf("pros found: %v", got)
	}
	if _, ok := list[0].(map[string]any)["ids"]; ok {
		t.Error("the roster's steamids are sent to the page; the pros found are enough")
	}

	// The catalogue and the runner name the admin who uploaded it.
	_, demos := call(t, mux, owner, "GET", "/admin/demos", "")
	if d := demos["demos"].([]any)[0].(map[string]any); d["uploaderAdmin"] != owner || d["owner"] != nil {
		t.Errorf("demos row: %v", d)
	}
	_, runner := call(t, mux, owner, "GET", "/admin/runner", "")
	if j := runner["jobs"].([]any)[0].(map[string]any); j["uploaderAdmin"] != owner {
		t.Errorf("runner row: %v", j)
	}

	// Without a bucket the box says uploads are off rather than failing.
	s.Uploads.Store = nil
	if code, body := call(t, mux, owner, "GET", "/admin/uploads", ""); code != http.StatusOK || body["configured"] != false {
		t.Errorf("unconfigured list: %d %v", code, body)
	}
	if code, _ := call(t, mux, owner, "POST", "/admin/uploads", `{"filename":"b.dem","size":10,"sha256":"`+strings.Repeat("d", 64)+`"}`); code != http.StatusServiceUnavailable {
		t.Errorf("unconfigured start: %d", code)
	}
}
