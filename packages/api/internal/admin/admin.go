// Package admin is the dashboard's backend: /admin/* on the API, reached by
// the dashboard (packages/admin) as /api/admin/* through its own Worker.
//
// The dashboard is a separate site from the one players use, with separate
// accounts: an admin is an email address, signed in through Cloudflare
// Access, and holds admin roles; a player is a Steam account on the site.
// These routes know only the first. The site's Steam session is never read
// here, so being signed in to the site - or anything running on it - can
// reach nothing below.
//
// Every route names the one permission it needs (packages/iam), and guard
// checks it against the database on each request - so a revoke takes effect
// at once, and the page hiding a button is a courtesy, never the check. The
// reads are plain SQL over the tables the rest of the system already writes:
// users, demos, jobs, workers, and the telemetry tables. Nothing here keeps
// state of its own.
package admin

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/api/internal/uploads"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/catalog"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/iam"
)

// Bucket is what the dashboard needs of storage: whether an upload is still
// there to retry, and a job's log. *store.Store, or nil when the server has
// no bucket keys.
type Bucket interface {
	Exists(ctx context.Context, key string) (bool, error)
	Get(ctx context.Context, key string) ([]byte, error)
}

// Publisher regenerates the demo index after a demo's declaration changes,
// and the Worker's list of who sees the pros' demos after a site role
// changes: *catalog.Publisher, or nil when the server cannot publish.
type Publisher interface {
	Publish(ctx context.Context, unlisting ...string) (catalog.Change, error)
	PublishViewers(ctx context.Context) (int, error)
}

type Service struct {
	DB        *pgxpool.Pool
	Bucket    Bucket
	Publisher Publisher
	// Identify says which admin account a request comes from: the
	// Cloudflare Access token, verified (cfaccess), or in local development
	// a fixed address. Nil turns the dashboard off - every route answers
	// 503 - which is how the API runs before Access is set up.
	Identify func(r *http.Request) (email string, err error)
	// Origin is the dashboard's own origin (ADMIN_ORIGIN). A request that
	// says it comes from anywhere else is refused.
	Origin string
	// Uploads takes demos uploaded from the dashboard (uploads.go): the same
	// service as the site's, which refuses every upload while it has no
	// bucket. Nil turns the upload box off.
	Uploads *uploads.Service
	// Site is the public site's origin, for links to a demo.
	Site        string
	SteamAPIKey string
	Log         *slog.Logger
}

// Register adds the admin routes to mux.
func (s *Service) Register(mux *http.ServeMux) {
	view := iam.ViewDashboard
	mux.HandleFunc("GET /admin/me", s.guard(view, s.me))
	mux.HandleFunc("GET /admin/overview", s.guard(view, s.overview))
	mux.HandleFunc("GET /admin/usage", s.guard(view, s.usage))
	mux.HandleFunc("GET /admin/people", s.guard(view, s.people))
	mux.HandleFunc("GET /admin/runner", s.guard(view, s.runner))
	mux.HandleFunc("GET /admin/jobs/{id}/log", s.guard(view, s.jobLog))
	mux.HandleFunc("POST /admin/jobs/{id}/retry", s.guard(iam.ManageJobs, s.retryJob))
	mux.HandleFunc("GET /admin/telemetry", s.guard(view, s.telemetry))
	mux.HandleFunc("GET /admin/demos", s.guard(view, s.demos))
	mux.HandleFunc("PATCH /admin/demos/{name}", s.guard(iam.ManageDemos, s.updateDemo))
	mux.HandleFunc("GET /admin/uploads", s.guard(iam.AddDemos, s.listUploads))
	mux.HandleFunc("POST /admin/uploads", s.guard(iam.AddDemos, s.startUpload))
	mux.HandleFunc("POST /admin/uploads/{id}/complete", s.guard(iam.AddDemos, s.completeUpload))
	mux.HandleFunc("GET /admin/pros", s.guard(view, s.pros))
	mux.HandleFunc("POST /admin/pros", s.guard(iam.ManagePros, s.addPro))
	mux.HandleFunc("PUT /admin/pros/{slug}", s.guard(iam.ManagePros, s.updatePro))
	mux.HandleFunc("DELETE /admin/pros/{slug}", s.guard(iam.ManagePros, s.removePro))
	mux.HandleFunc("GET /admin/access", s.guard(view, s.access))
	mux.HandleFunc("POST /admin/admins", s.guard(iam.ManageAdmins, s.grantAdmin))
	mux.HandleFunc("DELETE /admin/admins/{email}/{role}", s.guard(iam.ManageAdmins, s.revokeAdmin))
	mux.HandleFunc("POST /admin/members", s.guard(iam.ManageMembers, s.grantSite))
	mux.HandleFunc("DELETE /admin/members/{steamid}/{role}", s.guard(iam.ManageMembers, s.revokeSite))
	mux.HandleFunc("POST /admin/roles", s.guard(iam.ManageRoles, s.createRole))
	mux.HandleFunc("PUT /admin/roles/{name}", s.guard(iam.ManageRoles, s.updateRole))
	mux.HandleFunc("DELETE /admin/roles/{name}", s.guard(iam.ManageRoles, s.deleteRole))
	mux.HandleFunc("GET /admin/audit", s.guard(view, s.audit))
}

type handler func(w http.ResponseWriter, r *http.Request, by iam.Actor)

// guard lets a request through only from an admin account holding p.
//
// Who is asking comes from Identify - for real, a Cloudflare Access token
// the API verifies itself, since its own hostname is public and a request
// need not have come through Access at all. Then two more locks against
// another page making a signed-in admin's browser call these routes: a
// request that says it comes from another origin is refused (the
// dashboard's own calls are same-origin), and a change must come as JSON,
// which no form can send without a CORS preflight the API never grants
// these routes.
func (s *Service) guard(p iam.Permission, h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.Identify == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "the dashboard is not set up on this API: it needs ACCESS_TEAM and ACCESS_AUD (docs/admin.md)"})
			return
		}
		if o := r.Header.Get("Origin"); o != "" && o != s.Origin {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "the admin API answers only the dashboard's own origin"})
			return
		}
		email, err := s.Identify(r)
		if err != nil {
			s.Log.Warn("admin: unidentified request", "err", err, "path", r.URL.Path)
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "not signed in through Cloudflare Access"})
			return
		}
		perms, err := iam.ForAdmin(r.Context(), s.DB, email)
		if err != nil {
			s.fail(w, "permissions", err)
			return
		}
		if !perms.Has(p) {
			msg := "this needs the " + string(p) + " permission"
			if len(perms) == 0 {
				msg = email + " has no admin role; an owner grants one on the Access tab, or: demo-catalog grant " + email + " observer"
			}
			writeJSON(w, http.StatusForbidden, map[string]string{"error": msg, "email": email})
			return
		}
		if r.Method != http.MethodGet && !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "send changes as application/json"})
			return
		}
		if err := iam.Seen(r.Context(), s.DB, email); err != nil {
			s.Log.Warn("admin: last seen", "err", err)
		}
		h(w, r, iam.Actor{Email: email, Perms: perms})
	}
}

// me is who is signed in to the dashboard and what they may do.
func (s *Service) me(w http.ResponseWriter, r *http.Request, by iam.Actor) {
	writeJSON(w, http.StatusOK, map[string]any{
		"email":       by.Email,
		"permissions": by.Perms.List(),
		"site":        s.Site,
	})
}

// fail answers a refusal with its status and message, a uniqueness clash as
// a conflict, and anything else as a 500 whose detail stays in the log.
func (s *Service) fail(w http.ResponseWriter, what string, err error) {
	var refusal *iam.Error
	if errors.As(err, &refusal) {
		status := map[iam.Kind]int{
			iam.Invalid: http.StatusBadRequest, iam.Forbidden: http.StatusForbidden,
			iam.NotFound: http.StatusNotFound, iam.Conflict: http.StatusConflict,
		}[refusal.Kind]
		writeJSON(w, status, map[string]string{"error": refusal.Msg})
		return
	}
	// The uploads service's refusals carry their own status.
	var upload *uploads.Error
	if errors.As(err, &upload) {
		writeJSON(w, upload.Status, map[string]string{"error": upload.Msg})
		return
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "that clashes with something that already exists"})
		return
	}
	s.Log.Error("admin: "+what, "err", err)
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "something went wrong; the API's log has the detail"})
}

func refuse(k iam.Kind, msg string) error { return &iam.Error{Kind: k, Msg: msg} }

// readBody decodes a small JSON body into v.
func readBody(w http.ResponseWriter, r *http.Request, v any) error {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(v); err != nil {
		return refuse(iam.Invalid, "the request body is not the JSON this expects")
	}
	return nil
}

// intParam is a whole-number query parameter, clamped to [lo, hi].
func intParam(r *http.Request, name string, def, lo, hi int) int {
	n, err := strconv.Atoi(r.URL.Query().Get(name))
	if err != nil {
		return def
	}
	return max(lo, min(hi, n))
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	// Everything here is about people and is different for every viewer.
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// sid renders a steamid column as the string the page reads; "" for null.
func sid(n *int64) string {
	if n == nil {
		return ""
	}
	return strconv.FormatInt(*n, 10)
}
