// Command api serves the demo viewer's backend: Steam login, taking uploads
// into the processing queue (internal/uploads; demo-worker parses), the admin
// dashboard (internal/admin), and the site's own telemetry
// (internal/telemetry).
//
// One binary will eventually run both the HTTP API and the parse worker. They
// share the collector package and the database, and splitting them into two
// deployables would buy independent scaling that a two-person service does not
// need.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/api/internal/admin"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/api/internal/auth"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/api/internal/cfaccess"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/api/internal/config"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/api/internal/telemetry"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/api/internal/uploads"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/catalog"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/iam"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/store"
)

const sessionTTL = 30 * 24 * time.Hour

// version is the commit the image was built from, set by the Dockerfile
// (-X main.version). /health reports it, so a deploy can wait for the new
// revision to answer rather than for any revision to.
var version = "dev"

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connect database: %w", err)
	}
	defer pool.Close()

	// Ping at startup rather than on the first request: a bad connection string
	// should fail the deploy, not surface as a 500 to whoever arrives first.
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}
	log.Info("database ready")

	// The built-in roles are the code's: put them back to what it says, so a
	// permission added in this release reaches them before anyone asks.
	if err := iam.Sync(ctx, pool); err != nil {
		return fmt.Errorf("sync built-in roles: %w", err)
	}

	srv := &server{cfg: cfg, pool: pool, log: log}
	srv.admin = &admin.Service{DB: pool, Origin: cfg.AdminOrigin, Site: cfg.WebOrigin, SteamAPIKey: cfg.SteamAPIKey, Log: log}
	switch {
	case cfg.AccessTeam != "":
		v := &cfaccess.Verifier{Issuer: cfaccess.Issuer(cfg.AccessTeam), Audience: cfg.AccessAud, Client: &http.Client{Timeout: 10 * time.Second}}
		srv.admin.Identify = func(r *http.Request) (string, error) {
			id, err := v.FromRequest(r)
			return id.Email, err
		}
		log.Info("admin dashboard on", "access", v.Issuer, "origin", cfg.AdminOrigin)
	case cfg.AdminDevEmail != "":
		srv.admin.Identify = func(*http.Request) (string, error) { return cfg.AdminDevEmail, nil }
		log.Warn("admin dashboard in DEVELOPMENT mode: every request is " + cfg.AdminDevEmail)
	default:
		log.Warn("admin dashboard off: set ACCESS_TEAM, ACCESS_AUD and ADMIN_ORIGIN (docs/admin.md)")
	}

	// Uploads need the bucket. Without its keys the API still serves
	// sign-in, and says uploads are unavailable rather than failing to start.
	// The dashboard's retries, job logs and demo edits need it too.
	srv.uploads = &uploads.Service{DB: pool, Cfg: cfg.Uploads}
	// The dashboard uploads the pros' games through the same service; it
	// refuses every upload while Store is nil, as the site's does.
	srv.admin.Uploads = srv.uploads
	if st, err := store.FromEnv(); err != nil {
		log.Warn("uploads off", "why", err.Error())
	} else {
		srv.uploads.Store = st
		srv.admin.Bucket = st
		log.Info("uploads on")
		// Changing a demo from the dashboard regenerates the index, which
		// lists each demo's pros: it needs the pro catalogue, which the image
		// carries (Dockerfile) and a local run reads from web/src.
		if pros, err := catalog.LoadPros(cfg.ProsPath); err != nil {
			log.Warn("demo editing off", "why", err.Error())
		} else {
			srv.admin.Publisher = &catalog.Publisher{DB: pool, Store: st, Pros: pros, Log: io.Discard}
			srv.admin.Pros = pros
		}
	}
	// Left over from before the uploader role: say so rather than let
	// someone edit it and wonder why nothing changes.
	if os.Getenv("UPLOADERS") != "" {
		log.Warn("UPLOADERS is no longer read; who may upload is the uploader role (the admin page, or demo-catalog grant <steamid> uploader)")
	}

	srv.metrics = &telemetry.Recorder{DB: pool, Log: log}
	metricsDone := make(chan struct{})
	go func() {
		srv.metrics.Run(ctx)
		close(metricsDone)
	}()

	httpSrv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           srv.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Info("listening", "port", cfg.Port)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("serve", "err", err)
			stop()
		}
	}()

	<-ctx.Done()
	log.Info("shutting down")

	// Fly sends SIGTERM before replacing a machine; draining in-flight requests
	// keeps a deploy from cutting someone off mid-response.
	shutCtx, cancelShut := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancelShut()
	err = httpSrv.Shutdown(shutCtx)
	// The last minute's request counts, written before the pool closes.
	<-metricsDone
	return err
}

type server struct {
	cfg     *config.Config
	pool    *pgxpool.Pool
	log     *slog.Logger
	uploads *uploads.Service
	admin   *admin.Service
	metrics *telemetry.Recorder
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.health)
	mux.HandleFunc("GET /auth/steam/login", s.steamLogin)
	mux.HandleFunc("GET /auth/steam/callback", s.steamCallback)
	mux.HandleFunc("POST /auth/logout", s.logout)
	mux.HandleFunc("GET /me", s.me)
	mux.HandleFunc("GET /uploads", s.listUploads)
	mux.HandleFunc("POST /uploads", s.startUpload)
	mux.HandleFunc("POST /uploads/{id}/complete", s.completeUpload)
	mux.Handle("POST /events", &telemetry.Intake{DB: s.pool, Log: s.log, Viewer: s.viewer})
	s.admin.Register(mux)
	// Outside CORS and the mux, so every answer is counted - a preflight
	// excepted - including the ones that never reach a handler.
	return s.metrics.Middleware(s.withCORS(mux))
}

// viewer is the signed-in steamid on a request, or 0.
func (s *server) viewer(r *http.Request) uint64 {
	sess, err := auth.FromRequest(s.cfg.SessionKey, r)
	if err != nil {
		return 0
	}
	return sess.SteamID
}

// withCORS allows exactly the configured frontend origin. Credentials are
// required because the session is a cookie, and a wildcard origin is not
// permitted alongside credentials - so this must be the specific origin.
//
// Never on /admin/*: the dashboard calls its API same-origin through its own
// Worker, so it needs no CORS, and granting the public site's origin there
// would hand anything running on that site a way in.
func (s *server) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") == s.cfg.WebOrigin && !strings.HasPrefix(r.URL.Path, "/admin/") {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", s.cfg.WebOrigin)
			h.Set("Access-Control-Allow-Credentials", "true")
			h.Set("Access-Control-Allow-Headers", "Content-Type")
			h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			h.Set("Vary", "Origin")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// health is what Fly polls. It checks the database too, so a machine that has
// lost its connection is taken out of rotation instead of accepting traffic it
// cannot serve.
func (s *server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	if err := s.pool.Ping(ctx); err != nil {
		s.log.Error("health: database unreachable", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"status": "degraded", "database": "unreachable",
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "database": "ok", "version": version})
}

func (s *server) steamLogin(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, auth.RedirectURL(s.cfg.PublicURL, s.cfg.PublicURL+"/auth/steam/callback"), http.StatusFound)
}

func (s *server) steamCallback(w http.ResponseWriter, r *http.Request) {
	steamID, err := auth.Verify(r.Context(), auth.DefaultClient, r.URL.Query(), s.cfg.PublicURL+"/auth/steam/callback")
	if err != nil {
		s.log.Warn("steam login rejected", "err", err)
		http.Error(w, "steam login failed", http.StatusUnauthorized)
		return
	}

	// OpenID proves which account signed in and says nothing else, so the
	// name and avatar come from the Steam Web API - on every login, which is
	// what picks up a rename without a separate sync. Best effort: a missing
	// key or a slow Steam must not stop anyone signing in, so a failed lookup
	// keeps whatever was stored before (null here, COALESCE below), and a
	// first-time user without one is named by their steamid.
	var name, avatar *string
	if s.cfg.SteamAPIKey != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
		prof, err := auth.FetchProfile(ctx, auth.DefaultClient, s.cfg.SteamAPIKey, steamID)
		cancel()
		if err != nil {
			s.log.Warn("steam profile lookup failed; keeping the stored name", "err", err, "steamid", steamID)
		} else {
			name = &prof.Name
			if prof.Avatar != "" {
				avatar = &prof.Avatar
			}
		}
	}

	const q = `
		INSERT INTO users (steamid, display_name, avatar_url)
		VALUES ($1, COALESCE($2, $4), $3)
		ON CONFLICT (steamid) DO UPDATE SET
			last_seen_at = now(),
			display_name = COALESCE($2, users.display_name),
			avatar_url   = COALESCE($3, users.avatar_url)`
	if _, err := s.pool.Exec(r.Context(), q, int64(steamID), name, avatar, fmt.Sprint(steamID)); err != nil {
		s.log.Error("upsert user", "err", err, "steamid", steamID)
		http.Error(w, "could not sign you in", http.StatusInternalServerError)
		return
	}

	auth.SetCookie(w, s.cfg.SessionKey, auth.Session{
		SteamID: steamID,
		Expires: time.Now().Add(sessionTTL),
	})
	s.log.Info("login", "steamid", steamID)
	http.Redirect(w, r, s.cfg.WebOrigin, http.StatusFound)
}

func (s *server) logout(w http.ResponseWriter, r *http.Request) {
	auth.ClearCookie(w)
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) me(w http.ResponseWriter, r *http.Request) {
	sess, err := auth.FromRequest(s.cfg.SessionKey, r)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "not signed in"})
		return
	}

	var name string
	var avatar *string
	const q = `SELECT display_name, avatar_url FROM users WHERE steamid = $1`
	if err := s.pool.QueryRow(r.Context(), q, int64(sess.SteamID)).Scan(&name, &avatar); err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "not signed in"})
		return
	}

	// What the account may do, so the page can say what it will not show
	// rather than look empty: the Pros section, for one. Only a hint - the
	// Worker and each endpoint decide for themselves - so a failed lookup
	// reads as no permissions rather than failing the sign-in check.
	perms, err := iam.ForSteam(r.Context(), s.pool, sess.SteamID)
	if err != nil {
		s.log.Warn("permissions for /me", "err", err)
	}
	list := perms.List()
	if list == nil {
		list = []string{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		// A steamid exceeds what JSON numbers hold safely, so it goes as a
		// string - the same reason Player.id is a string in the payload.
		"steamid":     fmt.Sprint(sess.SteamID),
		"name":        name,
		"avatar":      avatar,
		"permissions": list,
	})
}

// listUploads is the signed-in person's recent uploads, and whether they may
// upload at all - what the Upload button and the status rows are drawn from.
func (s *server) listUploads(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.session(w, r)
	if !ok {
		return
	}
	list, err := s.uploads.List(r.Context(), uploads.Uploader{SteamID: sess.SteamID})
	if err != nil {
		s.fail(w, "list uploads", err)
		return
	}
	// A failed check reads as "cannot upload" rather than failing the list.
	canUpload, err := s.uploads.Allowed(r.Context(), sess.SteamID)
	if err != nil {
		s.log.Warn("uploader check", "err", err)
	}
	body := map[string]any{
		"canUpload": canUpload,
		"maxBytes":  s.cfg.Uploads.MaxBytes,
		"uploads":   list,
	}
	// Left out rather than failing the list: the rows matter more than the
	// note about them.
	if online, err := s.uploads.Online(r.Context()); err != nil {
		s.log.Warn("worker status", "err", err)
	} else {
		body["processing"] = map[string]bool{"online": online}
	}
	writeJSON(w, http.StatusOK, body)
}

func (s *server) startUpload(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.session(w, r)
	if !ok {
		return
	}
	var req uploads.Request
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "expected {filename, size, sha256}"})
		return
	}
	ticket, err := s.uploads.Start(r.Context(), sess.SteamID, req)
	if err != nil {
		s.fail(w, "start upload", err)
		return
	}
	status := http.StatusCreated
	if ticket.Duplicate || ticket.URL == "" {
		status = http.StatusOK
	}
	s.log.Info("upload started", "steamid", sess.SteamID, "demo", ticket.Upload.Name, "duplicate", ticket.Duplicate, "bytes", req.Size)
	writeJSON(w, status, ticket)
}

func (s *server) completeUpload(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.session(w, r)
	if !ok {
		return
	}
	u, err := s.uploads.Complete(r.Context(), uploads.Uploader{SteamID: sess.SteamID}, r.PathValue("id"))
	if err != nil {
		s.fail(w, "complete upload", err)
		return
	}
	s.log.Info("upload queued", "steamid", sess.SteamID, "demo", u.Name)
	writeJSON(w, http.StatusOK, u)
}

// session is the signed-in person, or a 401 written and false.
func (s *server) session(w http.ResponseWriter, r *http.Request) (auth.Session, bool) {
	sess, err := auth.FromRequest(s.cfg.SessionKey, r)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "not signed in"})
		return auth.Session{}, false
	}
	return sess, true
}

// fail answers a refusal with its own status and message, and anything else
// as a 500 whose detail stays in the log.
func (s *server) fail(w http.ResponseWriter, what string, err error) {
	var refusal *uploads.Error
	if errors.As(err, &refusal) {
		writeJSON(w, refusal.Status, map[string]string{"error": refusal.Msg})
		return
	}
	s.log.Error(what, "err", err)
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "something went wrong; try again"})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
