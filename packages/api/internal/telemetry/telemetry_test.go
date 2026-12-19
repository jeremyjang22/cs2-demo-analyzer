package telemetry

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBucket(t *testing.T) {
	for ms, want := range map[int]int{0: 0, 10: 0, 11: 1, 100: 3, 2500: 7, 2501: 8, 60000: 8} {
		if got := Bucket(ms); got != want {
			t.Errorf("Bucket(%d) = %d, want %d", ms, got, want)
		}
	}
}

func TestQuantile(t *testing.T) {
	// 90 fast requests, 9 at about 200 ms, 1 that took 7 s.
	h := make([]int64, len(Bounds)+1)
	h[0], h[4], h[8] = 90, 9, 1
	if got := Quantile(h, 0.5, 7000); got != 10 {
		t.Errorf("p50 = %d, want 10", got)
	}
	if got := Quantile(h, 0.95, 7000); got != 250 {
		t.Errorf("p95 = %d, want 250", got)
	}
	if got := Quantile(h, 1, 7000); got != 7000 {
		t.Errorf("p100 = %d, want the max", got)
	}
	// A bucket's bound never claims more than was seen.
	if got := Quantile([]int64{0, 0, 0, 0, 0, 0, 0, 3, 0}, 0.5, 1200); got != 1200 {
		t.Errorf("p50 = %d, want max 1200 below the 2500 bound", got)
	}
	if got := Quantile(make([]int64, 9), 0.5, 0); got != 0 {
		t.Errorf("empty = %d", got)
	}
}

// The mux sets r.Pattern on the request it is handed; the recorder reads it
// afterwards from outside. If Go ever stops doing that, every route would
// read "unmatched" and the dashboard would quietly lose its breakdown.
func TestMiddlewareSeesTheRoute(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /uploads/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {})
	rec := &Recorder{}
	h := rec.Middleware(mux)
	for _, path := range []string{"/uploads/a", "/uploads/b", "/health", "/wp-login.php"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", path, nil))
	}
	got := map[string]int{}
	for k, a := range rec.cur {
		got[k.route+" "+http.StatusText(k.status)] += a.count
	}
	want := map[string]int{"GET /uploads/{id} I'm a teapot": 2, "unmatched Not Found": 1}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for k, n := range want {
		if got[k] != n {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestObserveAddsUp(t *testing.T) {
	rec := &Recorder{}
	at := time.Date(2026, 12, 18, 10, 0, 30, 0, time.UTC)
	rec.Observe(at, "GET /me", 200, 5*time.Millisecond)
	rec.Observe(at.Add(20*time.Second), "GET /me", 200, 300*time.Millisecond)
	if len(rec.cur) != 1 {
		t.Fatalf("one minute, one route: %d rows", len(rec.cur))
	}
	for _, a := range rec.cur {
		if a.count != 2 || a.totalMS != 305 || a.maxMS != 300 || a.buckets[0] != 1 || a.buckets[5] != 1 {
			t.Fatalf("%+v", a)
		}
	}
}

func TestClean(t *testing.T) {
	visitor := "3f2b8c1e-4d5a-4b6c-8d7e-9f0a1b2c3d4e"
	if _, ok := Clean(Report{Visitor: "not-a-uuid"}); ok {
		t.Error("accepted a bad visitor id")
	}
	got, ok := Clean(Report{Visitor: visitor, Events: []Event{
		{Kind: "view", View: "viewer", Demo: "nukepug", Referrer: "WWW.Reddit.com", Device: "mobile", Detail: "dropped"},
		{Kind: "view", View: "viewer", Demo: "../../etc", Referrer: "https://x.com/path?q"},
		{Kind: "click", View: "home"},
		{Kind: "view", View: "Home; DROP"},
		{Kind: "error", View: "home", Detail: strings.Repeat("é", 600)},
	}})
	if !ok || len(got) != 3 {
		t.Fatalf("%v %+v", ok, got)
	}
	if got[0].Referrer != "www.reddit.com" || got[0].Detail != "" || got[0].Device != "mobile" {
		t.Errorf("first: %+v", got[0])
	}
	if got[1].Demo != "" || got[1].Referrer != "" {
		t.Errorf("a bad demo name or a full URL got through: %+v", got[1])
	}
	if n := len([]rune(got[2].Detail)); n != 500 {
		t.Errorf("error detail is %d characters", n)
	}
	many := make([]Event, 50)
	for i := range many {
		many[i] = Event{Kind: "view", View: "home"}
	}
	if got, _ := Clean(Report{Visitor: visitor, Events: many}); len(got) != MaxBatch {
		t.Errorf("kept %d of 50", len(got))
	}
}

func TestAllow(t *testing.T) {
	in := &Intake{}
	if !in.allow("a", limitPerVisitor) {
		t.Fatal("refused the first minute's worth")
	}
	if in.allow("a", 1) {
		t.Fatal("one visitor went past the limit")
	}
	if !in.allow("b", 1) {
		t.Fatal("another visitor was held to the first one's limit")
	}
}
