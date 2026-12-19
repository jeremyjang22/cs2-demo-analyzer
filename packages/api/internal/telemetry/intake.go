package telemetry

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Event is one thing a page reports: a view of a route, or a script error.
type Event struct {
	Kind     string `json:"kind"` // view | error
	View     string `json:"view"`
	Demo     string `json:"demo,omitempty"`
	Referrer string `json:"referrer,omitempty"`
	Device   string `json:"device,omitempty"`
	Detail   string `json:"detail,omitempty"`
}

// Report is what the page sends: who is looking, by the random id it keeps,
// and what happened.
type Report struct {
	Visitor string  `json:"visitor"`
	Events  []Event `json:"events"`
}

var (
	uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	viewPattern = regexp.MustCompile(`^[a-z]{1,20}$`)
	// The same rule as demos.name, so a demo here joins to the catalogue.
	demoPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	hostPattern = regexp.MustCompile(`^[a-z0-9.-]{1,100}$`)
)

// MaxBatch is the most events one report may carry. The page sends one or
// two at a time; this is room for a burst of errors, not for a flood.
const MaxBatch = 20

// Clean is the report's events that are worth keeping, tidied: anything
// malformed is dropped rather than refusing the batch, because a report is
// fire-and-forget and the page will never hear the refusal. ok is false when
// the visitor id itself is unusable.
func Clean(r Report) (out []Event, ok bool) {
	if !uuidPattern.MatchString(r.Visitor) {
		return nil, false
	}
	for _, e := range r.Events {
		if len(out) == MaxBatch {
			break
		}
		if e.Kind != "view" && e.Kind != "error" || !viewPattern.MatchString(e.View) {
			continue
		}
		if e.Demo != "" && !demoPattern.MatchString(e.Demo) {
			e.Demo = ""
		}
		e.Referrer = strings.ToLower(e.Referrer)
		if !hostPattern.MatchString(e.Referrer) {
			e.Referrer = ""
		}
		if e.Device != "mobile" && e.Device != "desktop" {
			e.Device = ""
		}
		if e.Kind == "view" {
			e.Detail = ""
		} else if r := []rune(strings.TrimSpace(e.Detail)); len(r) > 500 {
			e.Detail = string(r[:500])
		} else {
			e.Detail = string(r)
		}
		out = append(out, e)
	}
	return out, true
}

// Intake is POST /events: the page reporting views and errors. Signed out
// is fine - most visitors are - and the account, when there is one, comes
// from the session cookie, never from the body.
type Intake struct {
	DB  *pgxpool.Pool
	Log *slog.Logger
	// Viewer is the signed-in steamid on a request, or 0.
	Viewer func(*http.Request) uint64

	mu      sync.Mutex
	window  time.Time
	perID   map[string]int
	overall int
}

// Per minute: what one visitor may report, and everyone together. Far above
// what a person browsing produces, and low enough that someone scripting
// fake reports fills the table slowly.
const (
	limitPerVisitor = 120
	limitOverall    = 3000
)

func (in *Intake) allow(visitor string, n int) bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	now := time.Now().Truncate(time.Minute)
	if !now.Equal(in.window) {
		in.window, in.perID, in.overall = now, map[string]int{}, 0
	}
	if in.perID[visitor]+n > limitPerVisitor || in.overall+n > limitOverall {
		return false
	}
	in.perID[visitor] += n
	in.overall += n
	return true
}

func (in *Intake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var rep Report
	// sendBeacon posts text/plain unless told otherwise, so the content type
	// is not checked: the body is JSON or it is nothing.
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&rep); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	events, ok := Clean(rep)
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if len(events) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !in.allow(rep.Visitor, len(events)) {
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	var steamid *int64
	if id := in.Viewer(r); id != 0 {
		n := int64(id)
		steamid = &n
	}
	batch := &pgx.Batch{}
	for _, e := range events {
		batch.Queue(`INSERT INTO events (kind, visitor, steamid, view, demo, referrer, device, detail)
VALUES ($1::event_kind, $2::uuid, $3, $4, nullif($5, ''), nullif($6, ''), nullif($7, ''), nullif($8, ''))`,
			e.Kind, rep.Visitor, steamid, e.View, e.Demo, e.Referrer, e.Device, e.Detail)
	}
	if err := in.DB.SendBatch(r.Context(), batch).Close(); err != nil {
		in.Log.Warn("telemetry: events", "err", err)
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
