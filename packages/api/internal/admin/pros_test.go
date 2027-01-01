package admin

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/iam"
)

// The Pros tab, as far as the API goes: who may look and who may change,
// what a change writes to the audit log, that every change republishes the
// index the site reads the catalogue from, and the games each account is in.
func TestProsFromTheDashboard(t *testing.T) {
	db, mux, _, pub := setup(t)
	ctx := context.Background()
	const main, alt = "76561198074762801", "76561198999999999"

	for _, r := range iam.Builtins {
		if r.Name == "admin" && !iam.NewSet(r.Permissions...).Has(iam.ManagePros) {
			t.Error("the admin role cannot manage the pros")
		}
	}

	// Looking is for anyone on the dashboard; changing is pros.manage.
	if code, body := call(t, mux, observer, "GET", "/admin/pros", ""); code != http.StatusOK || body["canEdit"] != true {
		t.Errorf("an observer looks: %d %v", code, body)
	}
	add := `{"slug":"m0nesy","name":" m0NESY ","steamids":["` + main + `"]}`
	if code, _ := call(t, mux, observer, "POST", "/admin/pros", add); code != http.StatusForbidden {
		t.Errorf("an observer adds a pro: %d", code)
	}

	// Refused before anything is written, with the reason.
	code, body := call(t, mux, owner, "POST", "/admin/pros", `{"slug":"m0nesy","name":"m0NESY","steamids":["114497073"]}`)
	if code != http.StatusBadRequest || !strings.Contains(body["error"].(string), "17 digits") {
		t.Errorf("a 32-bit id: %d %v", code, body)
	}
	if pub.n != 0 {
		t.Errorf("a refused change published %d times", pub.n)
	}

	// Added: audited with what was given, and published.
	if code, body := call(t, mux, owner, "POST", "/admin/pros", add); code != http.StatusCreated || body["changed"] != true {
		t.Fatalf("add: %d %v", code, body)
	}
	if pub.n != 1 {
		t.Errorf("published %d times after adding", pub.n)
	}
	var actor, detail string
	db.QueryRow(ctx, `SELECT actor, detail::text FROM audit_log WHERE action = 'pro.add' AND target = 'm0nesy'`).Scan(&actor, &detail)
	if actor != owner || !strings.Contains(detail, `"name": "m0NESY"`) || !strings.Contains(detail, main) {
		t.Errorf("audit: %q %s", actor, detail)
	}
	if code, _ := call(t, mux, owner, "POST", "/admin/pros", add); code != http.StatusConflict {
		t.Errorf("the same slug again: %d", code)
	}

	// Changed: an alternate account and a team. The slug in the body is
	// ignored - it is the path's, and never changes.
	code, body = call(t, mux, owner, "PUT", "/admin/pros/m0nesy",
		`{"slug":"renamed","name":"m0NESY","team":"Falcons","steamids":["`+main+`","`+alt+`"]}`)
	if code != http.StatusOK || body["changed"] != true || body["slug"] != "m0nesy" {
		t.Errorf("update: %d %v", code, body)
	}
	db.QueryRow(ctx, `SELECT detail::text FROM audit_log WHERE action = 'pro.update' AND target = 'm0nesy'`).Scan(&detail)
	if !strings.Contains(detail, `"team": ["", "Falcons"]`) || !strings.Contains(detail, alt) || strings.Contains(detail, `"name"`) {
		t.Errorf("update audit: %s", detail)
	}
	// Saving what is already there changes, audits and publishes nothing.
	published := pub.n
	if code, body := call(t, mux, owner, "PUT", "/admin/pros/m0nesy",
		`{"name":"m0NESY","team":"Falcons","steamids":["`+alt+`","`+main+`"]}`); code != http.StatusOK || body["changed"] != false {
		t.Errorf("no change: %d %v", code, body)
	}
	if pub.n != published {
		t.Error("an unchanged pro was published")
	}

	// The list: games per pro and per account, so a wrong account shows.
	if _, err := db.Exec(ctx, `INSERT INTO demos (name, status, summary) VALUES ('g1', 'ready', $1)`,
		`{"games": 1, "ids": ["`+main+`", "`+player+`"]}`); err != nil {
		t.Fatal(err)
	}
	_, body = call(t, mux, observer, "GET", "/admin/pros", "")
	list := body["pros"].([]any)
	p := list[0].(map[string]any)
	accounts := p["accounts"].(map[string]any)
	if len(list) != 1 || p["team"] != "Falcons" || p["games"] != float64(1) || accounts[main] != float64(1) || accounts[alt] != float64(0) {
		t.Errorf("list: %v", list)
	}

	// Removed: audited with what they were; their game stays.
	if code, _ := call(t, mux, owner, "DELETE", "/admin/pros/m0nesy", `{}`); code != http.StatusOK {
		t.Errorf("remove: %d", code)
	}
	db.QueryRow(ctx, `SELECT detail::text FROM audit_log WHERE action = 'pro.remove' AND target = 'm0nesy'`).Scan(&detail)
	if !strings.Contains(detail, "Falcons") {
		t.Errorf("remove audit: %s", detail)
	}
	var demos int
	db.QueryRow(ctx, `SELECT count(*) FROM demos`).Scan(&demos)
	if demos != 1 {
		t.Errorf("%d demos after removing the pro", demos)
	}
	if code, _ := call(t, mux, owner, "DELETE", "/admin/pros/m0nesy", `{}`); code != http.StatusNotFound {
		t.Errorf("removing again: %d", code)
	}
}

// A server without the bucket cannot put a change on the site, so it
// refuses one rather than save what the site would not show.
func TestProsNeedAPublisher(t *testing.T) {
	db, _, _, _ := setup(t)
	s := &Service{DB: db, Origin: origin, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	s.Identify = func(r *http.Request) (string, error) { return r.Header.Get(asHeader), nil }
	mux := http.NewServeMux()
	s.Register(mux)
	if code, body := call(t, mux, owner, "GET", "/admin/pros", ""); code != http.StatusOK || body["canEdit"] != false {
		t.Errorf("list: %d %v", code, body)
	}
	code, _ := call(t, mux, owner, "POST", "/admin/pros", `{"slug":"x","name":"X","steamids":["76561198074762801"]}`)
	var n int
	db.QueryRow(context.Background(), `SELECT count(*) FROM pros`).Scan(&n)
	if code != http.StatusConflict || n != 0 {
		t.Errorf("without a publisher: %d, %d pros", code, n)
	}
}
