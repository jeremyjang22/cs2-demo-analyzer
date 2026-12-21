// Package telemetry is how the site measures itself: the API's own requests
// (Recorder), and page views and script errors the browser reports (Intake).
// Both land in Postgres beside everything else, so the dashboard reads them
// with the same queries and joins as people and demos, and no third service
// holds a copy of who looked at what.
package telemetry

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Bounds are the latency histogram's bucket edges, in milliseconds: a
// request lands in the first bucket whose bound it does not exceed, or the
// last, which is everything slower. Wide on purpose: they separate "instant",
// "fine", "slow" and "broken", which is what anyone reads a p95 for.
var Bounds = []int{10, 25, 50, 100, 250, 500, 1000, 2500}

// Bucket is the histogram index for a duration in milliseconds.
func Bucket(ms int) int {
	for i, b := range Bounds {
		if ms <= b {
			return i
		}
	}
	return len(Bounds)
}

// Quantile reads the q-th quantile (0..1) out of a histogram, as the upper
// bound of the bucket it falls in - an upper estimate, never an
// underestimate. The overflow bucket has no bound, so it answers max.
func Quantile(buckets []int64, q float64, max int) int {
	var total int64
	for _, n := range buckets {
		total += n
	}
	if total == 0 {
		return 0
	}
	want := int64(q*float64(total) + 0.999999)
	if want < 1 {
		want = 1
	}
	var seen int64
	for i, n := range buckets {
		seen += n
		if seen >= want {
			if i < len(Bounds) {
				return min(Bounds[i], max)
			}
			return max
		}
	}
	return max
}

type key struct {
	minute time.Time
	route  string
	status int
}

type agg struct {
	count   int
	totalMS int64
	maxMS   int
	buckets []int
}

// Recorder counts the API's requests in memory and writes the counts once a
// minute: a request costs a map update, never a database write.
type Recorder struct {
	DB  *pgxpool.Pool
	Log *slog.Logger

	mu  sync.Mutex
	cur map[key]*agg
}

// skip is what is not worth counting: Northflank's health checks, which
// would otherwise be most of the traffic and all of the noise.
var skip = map[string]bool{"GET /health": true}

// Middleware counts every request that passes through it. Wrap it outside
// the ServeMux: the mux sets r.Pattern on the request it is handed, so the
// route is known here once the handler returns.
func (rec *Recorder) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		route := r.Pattern
		if route == "" {
			// No route matched: one row for all of them, rather than one per
			// path a scanner tried.
			route = "unmatched"
		}
		if skip[route] || r.Method == http.MethodOptions {
			return
		}
		rec.Observe(start, route, sw.status, time.Since(start))
	})
}

// Observe counts one request.
func (rec *Recorder) Observe(at time.Time, route string, status int, d time.Duration) {
	ms := int(d.Milliseconds())
	k := key{minute: at.UTC().Truncate(time.Minute), route: route, status: status}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if rec.cur == nil {
		rec.cur = map[key]*agg{}
	}
	a := rec.cur[k]
	if a == nil {
		a = &agg{buckets: make([]int, len(Bounds)+1)}
		rec.cur[k] = a
	}
	a.count++
	a.totalMS += int64(ms)
	a.maxMS = max(a.maxMS, ms)
	a.buckets[Bucket(ms)]++
}

// Flush writes what has been counted since the last flush. Rows are added
// into, never replaced, so several API instances share them.
func (rec *Recorder) Flush(ctx context.Context) error {
	rec.mu.Lock()
	batch := rec.cur
	rec.cur = nil
	rec.mu.Unlock()
	for k, a := range batch {
		_, err := rec.DB.Exec(ctx, `
INSERT INTO api_metrics (minute, route, status, count, total_ms, max_ms, buckets)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (minute, route, status) DO UPDATE SET
    count    = api_metrics.count + EXCLUDED.count,
    total_ms = api_metrics.total_ms + EXCLUDED.total_ms,
    max_ms   = greatest(api_metrics.max_ms, EXCLUDED.max_ms),
    buckets  = (SELECT array_agg(coalesce(a, 0) + coalesce(b, 0) ORDER BY i)
                FROM unnest(api_metrics.buckets, EXCLUDED.buckets) WITH ORDINALITY AS t(a, b, i))`,
			k.minute, k.route, k.status, a.count, a.totalMS, a.maxMS, a.buckets)
		if err != nil {
			// Put back what did not get written, so a database blip loses
			// nothing; the next flush tries again.
			rec.mu.Lock()
			if rec.cur == nil {
				rec.cur = map[key]*agg{}
			}
			for k2, a2 := range batch {
				if old := rec.cur[k2]; old != nil {
					old.count += a2.count
					old.totalMS += a2.totalMS
					old.maxMS = max(old.maxMS, a2.maxMS)
					for i := range old.buckets {
						old.buckets[i] += a2.buckets[i]
					}
				} else {
					rec.cur[k2] = a2
				}
			}
			rec.mu.Unlock()
			return err
		}
		delete(batch, k)
	}
	return nil
}

// Keep is how long each kind of telemetry is kept.
const (
	KeepEvents  = 180 * 24 * time.Hour
	KeepMetrics = 90 * 24 * time.Hour
)

// Run flushes every minute and prunes old rows every few hours, until ctx
// ends; then it flushes once more, so a deploy loses no counts.
func (rec *Recorder) Run(ctx context.Context) {
	flush := time.NewTicker(time.Minute)
	defer flush.Stop()
	prune := time.NewTicker(6 * time.Hour)
	defer prune.Stop()
	rec.prune(ctx)
	for {
		select {
		case <-ctx.Done():
			final, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := rec.Flush(final); err != nil {
				rec.Log.Warn("telemetry: last flush", "err", err)
			}
			cancel()
			return
		case <-flush.C:
			if err := rec.Flush(ctx); err != nil {
				rec.Log.Warn("telemetry: flush", "err", err)
			}
		case <-prune.C:
			rec.prune(ctx)
		}
	}
}

// prune deletes telemetry past its keep. Every instance does it; deleting
// what is already deleted costs nothing.
func (rec *Recorder) prune(ctx context.Context) {
	for _, q := range []struct {
		sql  string
		keep time.Duration
	}{
		{`DELETE FROM events WHERE at < now() - make_interval(secs => $1)`, KeepEvents},
		{`DELETE FROM api_metrics WHERE minute < now() - make_interval(secs => $1)`, KeepMetrics},
	} {
		if _, err := rec.DB.Exec(ctx, q.sql, q.keep.Seconds()); err != nil && ctx.Err() == nil {
			rec.Log.Warn("telemetry: prune", "err", err)
		}
	}
}

type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.wrote {
		w.status, w.wrote = code, true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	w.wrote = true
	return w.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the real writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
