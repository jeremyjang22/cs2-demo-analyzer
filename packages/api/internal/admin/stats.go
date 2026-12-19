package admin

import (
	"context"
	"net/http"
	"sort"
	"time"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/api/internal/telemetry"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/iam"
)

// histogram adds up api_metrics' latency buckets since a time, for one route
// or ("") all of them.
func (s *Service) histogram(ctx context.Context, since time.Time, route string) ([]int64, error) {
	rows, err := s.DB.Query(ctx, `
SELECT i, sum(b)::bigint FROM api_metrics, unnest(buckets) WITH ORDINALITY AS u(b, i)
WHERE minute >= $1 AND ($2 = '' OR route = $2)
GROUP BY i ORDER BY i`, since, route)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	h := make([]int64, len(telemetry.Bounds)+1)
	for rows.Next() {
		var i, n int64
		if err := rows.Scan(&i, &n); err != nil {
			return nil, err
		}
		if i >= 1 && int(i) <= len(h) {
			h[i-1] = n
		}
	}
	return h, rows.Err()
}

func quantile(h []int64, q float64, maxMS int) int { return telemetry.Quantile(h, q, maxMS) }

// RouteStats is one API route over the window.
type RouteStats struct {
	Route        string `json:"route"`
	Count        int    `json:"count"`
	ClientErrors int    `json:"clientErrors"` // 4xx: mostly people signed out, which is normal
	ServerErrors int    `json:"serverErrors"` // 5xx: ours
	AvgMS        int    `json:"avgMs"`
	P50MS        int    `json:"p50Ms"`
	P95MS        int    `json:"p95Ms"`
	MaxMS        int    `json:"maxMs"`
}

type HourStats struct {
	At           time.Time `json:"at"`
	Count        int       `json:"count"`
	ServerErrors int       `json:"serverErrors"`
	P95MS        int       `json:"p95Ms"`
}

// ScriptError is one distinct error the page reported.
type ScriptError struct {
	Detail   string    `json:"detail"`
	View     string    `json:"view"`
	Count    int       `json:"count"`
	Visitors int       `json:"visitors"`
	Last     time.Time `json:"last"`
}

type TableSize struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
	Rows  int64  `json:"rows"`
}

type Telemetry struct {
	Hours         int           `json:"hours"`
	Routes        []RouteStats  `json:"routes"`
	Series        []HourStats   `json:"series"`
	ScriptErrors  []ScriptError `json:"scriptErrors"`
	DatabaseBytes int64         `json:"databaseBytes"`
	Tables        []TableSize   `json:"tables"`
	// Supabase's free plan: 500 MB of database. Here so the page can draw how
	// close it is without knowing which plan this runs on.
	DatabaseLimit int64 `json:"databaseLimit"`
}

const freePlanBytes = 500 << 20

func (s *Service) telemetry(w http.ResponseWriter, r *http.Request, _ iam.Actor) {
	ctx := r.Context()
	hours := intParam(r, "hours", 24, 1, 24*30)
	now := time.Now().UTC()
	since := now.Truncate(time.Hour).Add(-time.Duration(hours-1) * time.Hour)
	out := Telemetry{Hours: hours, Routes: []RouteStats{}, Series: []HourStats{}, ScriptErrors: []ScriptError{},
		Tables: []TableSize{}, DatabaseLimit: freePlanBytes}

	// Per route: counts, then each route's histogram for its percentiles.
	rows, err := s.DB.Query(ctx, `
SELECT route, sum(count)::int,
       coalesce(sum(count) FILTER (WHERE status BETWEEN 400 AND 499), 0)::int,
       coalesce(sum(count) FILTER (WHERE status >= 500), 0)::int,
       sum(total_ms)::bigint, max(max_ms)
FROM api_metrics WHERE minute >= $1 GROUP BY route`, since)
	if err != nil {
		s.fail(w, "telemetry routes", err)
		return
	}
	for rows.Next() {
		var rs RouteStats
		var total int64
		if err := rows.Scan(&rs.Route, &rs.Count, &rs.ClientErrors, &rs.ServerErrors, &total, &rs.MaxMS); err != nil {
			rows.Close()
			s.fail(w, "telemetry routes", err)
			return
		}
		if rs.Count > 0 {
			rs.AvgMS = int(total / int64(rs.Count))
		}
		out.Routes = append(out.Routes, rs)
	}
	rows.Close()
	hist, err := s.histograms(ctx, since, "route")
	if err != nil {
		s.fail(w, "telemetry routes", err)
		return
	}
	for i := range out.Routes {
		h := hist[out.Routes[i].Route]
		out.Routes[i].P50MS = quantile(h, 0.5, out.Routes[i].MaxMS)
		out.Routes[i].P95MS = quantile(h, 0.95, out.Routes[i].MaxMS)
	}
	sort.Slice(out.Routes, func(i, j int) bool { return out.Routes[i].Count > out.Routes[j].Count })

	// Per hour, every hour in the window, quiet ones included.
	byHour := map[time.Time]*HourStats{}
	rows, err = s.DB.Query(ctx, `
SELECT date_trunc('hour', minute), sum(count)::int, coalesce(sum(count) FILTER (WHERE status >= 500), 0)::int, max(max_ms)
FROM api_metrics WHERE minute >= $1 GROUP BY 1`, since)
	if err != nil {
		s.fail(w, "telemetry hours", err)
		return
	}
	maxByHour := map[time.Time]int{}
	for rows.Next() {
		var h HourStats
		var mx int
		if err := rows.Scan(&h.At, &h.Count, &h.ServerErrors, &mx); err != nil {
			rows.Close()
			s.fail(w, "telemetry hours", err)
			return
		}
		h.At = h.At.UTC()
		byHour[h.At] = &h
		maxByHour[h.At] = mx
	}
	rows.Close()
	hourHist, err := s.histograms(ctx, since, "date_trunc('hour', minute)")
	if err != nil {
		s.fail(w, "telemetry hours", err)
		return
	}
	for t := since; !t.After(now); t = t.Add(time.Hour) {
		h := HourStats{At: t}
		if got := byHour[t]; got != nil {
			h = *got
			h.P95MS = quantile(hourHist[t.Format(time.RFC3339)], 0.95, maxByHour[t])
		}
		out.Series = append(out.Series, h)
	}

	rows, err = s.DB.Query(ctx, `
SELECT detail, mode() WITHIN GROUP (ORDER BY view), count(*)::int, count(DISTINCT visitor)::int, max(at)
FROM events WHERE kind = 'error' AND at >= $1 AND detail IS NOT NULL
GROUP BY detail ORDER BY max(at) DESC LIMIT 25`, since)
	if err != nil {
		s.fail(w, "telemetry errors", err)
		return
	}
	for rows.Next() {
		var e ScriptError
		if err := rows.Scan(&e.Detail, &e.View, &e.Count, &e.Visitors, &e.Last); err != nil {
			rows.Close()
			s.fail(w, "telemetry errors", err)
			return
		}
		out.ScriptErrors = append(out.ScriptErrors, e)
	}
	rows.Close()

	if err := s.DB.QueryRow(ctx, `SELECT pg_database_size(current_database())`).Scan(&out.DatabaseBytes); err != nil {
		s.fail(w, "telemetry database", err)
		return
	}
	rows, err = s.DB.Query(ctx, `
SELECT c.relname, pg_total_relation_size(c.oid), greatest(c.reltuples, 0)::bigint
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = 'public' AND c.relkind = 'r'
ORDER BY 2 DESC`)
	if err != nil {
		s.fail(w, "telemetry tables", err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var t TableSize
		if err := rows.Scan(&t.Name, &t.Bytes, &t.Rows); err != nil {
			s.fail(w, "telemetry tables", err)
			return
		}
		out.Tables = append(out.Tables, t)
	}
	writeJSON(w, http.StatusOK, out)
}

// histograms adds up latency buckets since a time, grouped by an expression
// over api_metrics (a column or date_trunc, never input), keyed by its value
// as text - times as RFC 3339 in UTC.
func (s *Service) histograms(ctx context.Context, since time.Time, group string) (map[string][]int64, error) {
	rows, err := s.DB.Query(ctx, `
SELECT `+group+`, i, sum(b)::bigint FROM api_metrics, unnest(buckets) WITH ORDINALITY AS u(b, i)
WHERE minute >= $1 GROUP BY 1, 2`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]int64{}
	for rows.Next() {
		var g any
		var i, n int64
		if err := rows.Scan(&g, &i, &n); err != nil {
			return nil, err
		}
		var k string
		switch v := g.(type) {
		case string:
			k = v
		case time.Time:
			k = v.UTC().Format(time.RFC3339)
		}
		h := out[k]
		if h == nil {
			h = make([]int64, len(telemetry.Bounds)+1)
			out[k] = h
		}
		if i >= 1 && int(i) <= len(h) {
			h[i-1] = n
		}
	}
	return out, rows.Err()
}
