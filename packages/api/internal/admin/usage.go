package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/iam"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/worker"
)

// Overview is the dashboard's first screen: one number for each question
// someone opening it has.
type Overview struct {
	Visitors24h  int `json:"visitors24h"`
	Visitors7d   int `json:"visitors7d"`
	Views24h     int `json:"views24h"`
	Views7d      int `json:"views7d"`
	SignedIn7d   int `json:"signedIn7d"`
	ClientErrors int `json:"clientErrors24h"`

	Users      int `json:"users"`
	NewUsers7d int `json:"newUsers7d"`

	Demos map[string]int `json:"demos"` // by status

	WorkersOnline int        `json:"workersOnline"`
	Workers       int        `json:"workers"`
	Queued        int        `json:"queued"`
	Running       int        `json:"running"`
	OldestQueued  *time.Time `json:"oldestQueued,omitempty"`
	Done7d        int        `json:"done7d"`
	Failed7d      int        `json:"failed7d"`

	Requests24h     int `json:"requests24h"`
	ServerErrors24h int `json:"serverErrors24h"`
	P95ms24h        int `json:"p95ms24h"`

	DatabaseBytes int64 `json:"databaseBytes"`
}

func (s *Service) overview(w http.ResponseWriter, r *http.Request, _ iam.Actor) {
	ctx := r.Context()
	var o Overview
	steps := []func() error{
		func() error {
			return s.DB.QueryRow(ctx, `
SELECT count(DISTINCT visitor) FILTER (WHERE kind = 'view' AND at > now() - interval '24 hours'),
       count(DISTINCT visitor) FILTER (WHERE kind = 'view'),
       count(*) FILTER (WHERE kind = 'view' AND at > now() - interval '24 hours'),
       count(*) FILTER (WHERE kind = 'view'),
       count(DISTINCT steamid) FILTER (WHERE kind = 'view'),
       count(*) FILTER (WHERE kind = 'error' AND at > now() - interval '24 hours')
FROM events WHERE at > now() - interval '7 days'`).
				Scan(&o.Visitors24h, &o.Visitors7d, &o.Views24h, &o.Views7d, &o.SignedIn7d, &o.ClientErrors)
		},
		func() error {
			return s.DB.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE created_at > now() - interval '7 days') FROM users`).
				Scan(&o.Users, &o.NewUsers7d)
		},
		func() error {
			o.Demos = map[string]int{}
			rows, err := s.DB.Query(ctx, `SELECT status::text, count(*) FROM demos GROUP BY 1`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var st string
				var n int
				if err := rows.Scan(&st, &n); err != nil {
					return err
				}
				o.Demos[st] = n
			}
			return rows.Err()
		},
		func() error {
			return s.DB.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE seen_at > now() - make_interval(secs => $1)), count(*) FROM workers`,
				worker.LeaseFor.Seconds()).Scan(&o.WorkersOnline, &o.Workers)
		},
		func() error {
			return s.DB.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE state = 'queued'), count(*) FILTER (WHERE state = 'running'),
       min(created_at) FILTER (WHERE state = 'queued'),
       count(*) FILTER (WHERE state = 'done' AND finished_at > now() - interval '7 days'),
       count(*) FILTER (WHERE state = 'failed' AND finished_at > now() - interval '7 days')
FROM jobs`).Scan(&o.Queued, &o.Running, &o.OldestQueued, &o.Done7d, &o.Failed7d)
		},
		func() error {
			var maxMS int
			if err := s.DB.QueryRow(ctx, `
SELECT coalesce(sum(count), 0), coalesce(sum(count) FILTER (WHERE status >= 500), 0), coalesce(max(max_ms), 0)
FROM api_metrics WHERE minute > now() - interval '24 hours'`).Scan(&o.Requests24h, &o.ServerErrors24h, &maxMS); err != nil {
				return err
			}
			h, err := s.histogram(ctx, time.Now().Add(-24*time.Hour), "")
			o.P95ms24h = quantile(h, 0.95, maxMS)
			return err
		},
		func() error {
			return s.DB.QueryRow(ctx, `SELECT pg_database_size(current_database())`).Scan(&o.DatabaseBytes)
		},
	}
	for _, step := range steps {
		if err := step(); err != nil {
			s.fail(w, "overview", err)
			return
		}
	}
	writeJSON(w, http.StatusOK, o)
}

var tzPattern = regexp.MustCompile(`^[A-Za-z]+(?:[/_+-][A-Za-z0-9]+)*$`)

// since is midnight days-1 days ago in the viewer's time zone, so "the last
// 30 days" means 30 calendar days where they are, today included - the
// owner is eight hours from UTC, and a day cut at UTC midnight splits their
// evening in two. An unknown zone is UTC.
func (s *Service) since(ctx context.Context, r *http.Request, days int) (time.Time, string, error) {
	tz := r.URL.Query().Get("tz")
	if !tzPattern.MatchString(tz) {
		tz = "UTC"
	}
	const q = `SELECT (date_trunc('day', now() AT TIME ZONE $2) - make_interval(days => $1 - 1)) AT TIME ZONE $2`
	var t time.Time
	err := s.DB.QueryRow(ctx, q, days, tz).Scan(&t)
	// Asking Postgres is the check: pg_timezone_names reads the whole zone
	// database on every call, and "time zone not recognized" is 22023.
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "22023" && tz != "UTC" {
		tz = "UTC"
		err = s.DB.QueryRow(ctx, q, days, tz).Scan(&t)
	}
	return t, tz, err
}

// Day is one calendar day of use.
type Day struct {
	Date     string `json:"date"`
	Views    int    `json:"views"`
	Visitors int    `json:"visitors"`
	SignedIn int    `json:"signedIn"`
	Errors   int    `json:"errors"`
}

// Count is a breakdown row: how often, and by how many people.
type Count struct {
	Name     string `json:"name"`
	Views    int    `json:"views"`
	Visitors int    `json:"visitors"`
}

type Usage struct {
	Since     time.Time `json:"since"`
	TZ        string    `json:"tz"`
	Days      []Day     `json:"days"`
	Views     int       `json:"views"`
	Visitors  int       `json:"visitors"`
	SignedIn  int       `json:"signedIn"`
	NewUsers  int       `json:"newUsers"`
	Pages     []Count   `json:"pages"`
	Demos     []Count   `json:"demos"`
	Referrers []Count   `json:"referrers"`
	Devices   []Count   `json:"devices"`
}

func (s *Service) usage(w http.ResponseWriter, r *http.Request, _ iam.Actor) {
	ctx := r.Context()
	days := intParam(r, "days", 30, 1, 180)
	since, tz, err := s.since(ctx, r, days)
	if err != nil {
		s.fail(w, "usage", err)
		return
	}
	u := Usage{Since: since, TZ: tz, Days: []Day{}}

	rows, err := s.DB.Query(ctx, `
WITH d AS (
    SELECT generate_series(($1 AT TIME ZONE $2)::date, (now() AT TIME ZONE $2)::date, interval '1 day')::date AS day
), e AS (
    SELECT (at AT TIME ZONE $2)::date AS day, kind, visitor, steamid FROM events WHERE at >= $1
)
SELECT d.day::text,
       count(*) FILTER (WHERE e.kind = 'view'),
       count(DISTINCT e.visitor) FILTER (WHERE e.kind = 'view'),
       count(DISTINCT e.steamid) FILTER (WHERE e.kind = 'view'),
       count(*) FILTER (WHERE e.kind = 'error')
FROM d LEFT JOIN e ON e.day = d.day
GROUP BY d.day ORDER BY d.day`, since, tz)
	if err != nil {
		s.fail(w, "usage days", err)
		return
	}
	for rows.Next() {
		var d Day
		if err := rows.Scan(&d.Date, &d.Views, &d.Visitors, &d.SignedIn, &d.Errors); err != nil {
			rows.Close()
			s.fail(w, "usage days", err)
			return
		}
		u.Days = append(u.Days, d)
	}
	rows.Close()

	err = s.DB.QueryRow(ctx, `
SELECT count(*), count(DISTINCT visitor), count(DISTINCT steamid),
       (SELECT count(*) FROM users WHERE created_at >= $1)
FROM events WHERE kind = 'view' AND at >= $1`, since).Scan(&u.Views, &u.Visitors, &u.SignedIn, &u.NewUsers)
	if err != nil {
		s.fail(w, "usage totals", err)
		return
	}

	breakdown := func(column string, limit int) ([]Count, error) {
		// column is one of four literals below, never input.
		rows, err := s.DB.Query(ctx, `
SELECT `+column+`, count(*), count(DISTINCT visitor) FROM events
WHERE kind = 'view' AND at >= $1 AND `+column+` IS NOT NULL
GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT $2`, since, limit)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []Count{}
		for rows.Next() {
			var c Count
			if err := rows.Scan(&c.Name, &c.Views, &c.Visitors); err != nil {
				return nil, err
			}
			out = append(out, c)
		}
		return out, rows.Err()
	}
	for _, b := range []struct {
		dst    *[]Count
		column string
		limit  int
	}{
		{&u.Pages, "view", 20},
		{&u.Demos, "demo", 15},
		{&u.Referrers, "referrer", 10},
		{&u.Devices, "coalesce(device, 'unknown')", 5},
	} {
		if *b.dst, err = breakdown(b.column, b.limit); err != nil {
			s.fail(w, "usage "+b.column, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, u)
}

// Person is anyone who has signed in or holds a role.
type Person struct {
	SteamID    string           `json:"steamid"`
	Name       string           `json:"name,omitempty"`
	Avatar     string           `json:"avatar,omitempty"`
	SignedUp   *time.Time       `json:"signedUp,omitempty"`
	LastSignIn *time.Time       `json:"lastSignIn,omitempty"`
	LastActive *time.Time       `json:"lastActive,omitempty"`
	Views30d   int              `json:"views30d"`
	Uploads    int              `json:"uploads"`
	Roles      []iam.Membership `json:"roles"`
}

func (s *Service) people(w http.ResponseWriter, r *http.Request, _ iam.Actor) {
	rows, err := s.DB.Query(r.Context(), `
WITH ids AS (SELECT steamid FROM users UNION SELECT steamid FROM site_members),
ev AS (
    SELECT steamid, max(at) AS last_active,
           count(*) FILTER (WHERE kind = 'view' AND at > now() - interval '30 days') AS views
    FROM events WHERE steamid IS NOT NULL GROUP BY steamid
),
up AS (SELECT uploaded_by AS steamid, count(*) AS uploads FROM demos WHERE uploaded_by IS NOT NULL GROUP BY 1),
rm AS (
    SELECT steamid, json_agg(json_build_object(
               'role', role, 'note', coalesce(note, ''), 'grantedBy', coalesce(granted_by, ''),
               'grantedAt', granted_at) ORDER BY role) AS roles
    FROM site_members GROUP BY steamid
)
SELECT ids.steamid, coalesce(u.display_name, ''), coalesce(u.avatar_url, ''), u.created_at, u.last_seen_at,
       ev.last_active, coalesce(ev.views, 0), coalesce(up.uploads, 0), coalesce(rm.roles, '[]'::json)
FROM ids
LEFT JOIN users u USING (steamid) LEFT JOIN ev USING (steamid)
LEFT JOIN up USING (steamid) LEFT JOIN rm USING (steamid)
ORDER BY greatest(ev.last_active, u.last_seen_at) DESC NULLS LAST, ids.steamid`)
	if err != nil {
		s.fail(w, "people", err)
		return
	}
	defer rows.Close()
	out := []Person{}
	for rows.Next() {
		var p Person
		var id int64
		var roles []byte
		if err := rows.Scan(&id, &p.Name, &p.Avatar, &p.SignedUp, &p.LastSignIn, &p.LastActive, &p.Views30d, &p.Uploads, &roles); err != nil {
			s.fail(w, "people", err)
			return
		}
		p.SteamID = sid(&id)
		if err := json.Unmarshal(roles, &p.Roles); err != nil {
			s.fail(w, "people roles", err)
			return
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		s.fail(w, "people", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"people": out})
}
