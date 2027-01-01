package admin

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/iam"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/store"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/worker"
)

// WorkerRow is one machine that has run demo-worker.
type WorkerRow struct {
	Name      string    `json:"name"`
	Version   string    `json:"version"`
	StartedAt time.Time `json:"startedAt"`
	SeenAt    time.Time `json:"seenAt"`
	// Reported in within a lease: the same test the upload page uses to say
	// whether processing is waiting on a machine that is off.
	Online bool   `json:"online"`
	JobID  *int64 `json:"jobId,omitempty"`
	Demo   string `json:"demo,omitempty"`
}

// JobRow is one processing job, as of its latest attempt.
type JobRow struct {
	ID         int64  `json:"id"`
	Demo       string `json:"demo"`
	DemoStatus string `json:"demoStatus"`
	Uploader   string `json:"uploader,omitempty"`
	Name       string `json:"uploaderName,omitempty"`
	// The admin account that uploaded it from the dashboard, instead.
	UploaderAdmin string           `json:"uploaderAdmin,omitempty"`
	Size          int64            `json:"size"`
	State         string           `json:"state"`
	Attempts      int              `json:"attempts"`
	Error         string           `json:"error,omitempty"`
	Worker        string           `json:"worker,omitempty"`
	CreatedAt     time.Time        `json:"createdAt"`
	StartedAt     *time.Time       `json:"startedAt,omitempty"`
	FinishedAt    *time.Time       `json:"finishedAt,omitempty"`
	Steps         map[string]int64 `json:"steps,omitempty"`
}

// StepTime is how long one step of processing usually takes.
type StepTime struct {
	Step string `json:"step"`
	P50  int    `json:"p50ms"`
	P90  int    `json:"p90ms"`
	Jobs int    `json:"jobs"`
}

type JobDay struct {
	Date   string `json:"date"`
	Done   int    `json:"done"`
	Failed int    `json:"failed"`
}

type Runner struct {
	Workers      []WorkerRow `json:"workers"`
	Queued       int         `json:"queued"`
	Running      int         `json:"running"`
	OldestQueued *time.Time  `json:"oldestQueued,omitempty"`
	// Over the last 30 days: finished jobs, how long one took from start to
	// end (p50, p90), and how long one waited from upload to start - which is
	// mostly whether the owner's PC was on.
	Done      int        `json:"done30d"`
	Failed    int        `json:"failed30d"`
	RunP50    int        `json:"runP50ms"`
	RunP90    int        `json:"runP90ms"`
	WaitP50   int        `json:"waitP50ms"`
	Steps     []StepTime `json:"steps"`
	Days      []JobDay   `json:"days"`
	Jobs      []JobRow   `json:"jobs"`
	LeaseSecs int        `json:"leaseSeconds"`
	// Whether retrying is possible here at all: it needs the bucket, to check
	// the upload is still there.
	CanRetry bool `json:"canRetry"`
}

func (s *Service) runner(w http.ResponseWriter, r *http.Request, _ iam.Actor) {
	ctx := r.Context()
	out := Runner{Workers: []WorkerRow{}, Steps: []StepTime{}, Days: []JobDay{}, Jobs: []JobRow{},
		LeaseSecs: int(worker.LeaseFor.Seconds()), CanRetry: s.Bucket != nil}
	lease := worker.LeaseFor.Seconds()

	rows, err := s.DB.Query(ctx, `
SELECT w.name, w.version, w.started_at, w.seen_at, w.seen_at > now() - make_interval(secs => $1), w.job_id, coalesce(d.name, '')
FROM workers w LEFT JOIN jobs j ON j.id = w.job_id LEFT JOIN demos d ON d.id = j.demo_id
ORDER BY w.seen_at DESC`, lease)
	if err != nil {
		s.fail(w, "runner workers", err)
		return
	}
	for rows.Next() {
		var x WorkerRow
		if err := rows.Scan(&x.Name, &x.Version, &x.StartedAt, &x.SeenAt, &x.Online, &x.JobID, &x.Demo); err != nil {
			rows.Close()
			s.fail(w, "runner workers", err)
			return
		}
		out.Workers = append(out.Workers, x)
	}
	rows.Close()

	var runP50, runP90, waitP50 *float64
	if err := s.DB.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE state = 'queued'), count(*) FILTER (WHERE state = 'running'),
       min(created_at) FILTER (WHERE state = 'queued'),
       count(*) FILTER (WHERE state = 'done' AND finished_at > now() - interval '30 days'),
       count(*) FILTER (WHERE state = 'failed' AND finished_at > now() - interval '30 days'),
       percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM finished_at - started_at))
           FILTER (WHERE state = 'done' AND finished_at > now() - interval '30 days'),
       percentile_cont(0.9) WITHIN GROUP (ORDER BY extract(epoch FROM finished_at - started_at))
           FILTER (WHERE state = 'done' AND finished_at > now() - interval '30 days'),
       percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM started_at - created_at))
           FILTER (WHERE state = 'done' AND finished_at > now() - interval '30 days')
FROM jobs`).Scan(&out.Queued, &out.Running, &out.OldestQueued, &out.Done, &out.Failed, &runP50, &runP90, &waitP50); err != nil {
		s.fail(w, "runner queue", err)
		return
	}
	ms := func(sec *float64) int {
		if sec == nil {
			return 0
		}
		return int(*sec * 1000)
	}
	out.RunP50, out.RunP90, out.WaitP50 = ms(runP50), ms(runP90), ms(waitP50)

	// Steps are recorded in the order they ran; the earliest median start is
	// not stored, so they are ordered by how often they appear and then by
	// name, which puts every-job steps first.
	rows, err = s.DB.Query(ctx, `
SELECT k, percentile_cont(0.5) WITHIN GROUP (ORDER BY v::float8), percentile_cont(0.9) WITHIN GROUP (ORDER BY v::float8), count(*)
FROM jobs, jsonb_each_text(steps) AS s(k, v)
WHERE state = 'done' AND finished_at > now() - interval '30 days' AND jsonb_typeof(steps) = 'object'
GROUP BY k ORDER BY count(*) DESC, 2 DESC`)
	if err != nil {
		s.fail(w, "runner steps", err)
		return
	}
	for rows.Next() {
		var st StepTime
		var p50, p90 float64
		if err := rows.Scan(&st.Step, &p50, &p90, &st.Jobs); err != nil {
			rows.Close()
			s.fail(w, "runner steps", err)
			return
		}
		st.P50, st.P90 = int(p50), int(p90)
		out.Steps = append(out.Steps, st)
	}
	rows.Close()

	since, tz, err := s.since(ctx, r, 30)
	if err != nil {
		s.fail(w, "runner days", err)
		return
	}
	rows, err = s.DB.Query(ctx, `
WITH d AS (
    SELECT generate_series(($1 AT TIME ZONE $2)::date, (now() AT TIME ZONE $2)::date, interval '1 day')::date AS day
)
SELECT d.day::text, count(j.id) FILTER (WHERE j.state = 'done'), count(j.id) FILTER (WHERE j.state = 'failed')
FROM d LEFT JOIN jobs j ON (j.finished_at AT TIME ZONE $2)::date = d.day AND j.finished_at >= $1
GROUP BY d.day ORDER BY d.day`, since, tz)
	if err != nil {
		s.fail(w, "runner days", err)
		return
	}
	for rows.Next() {
		var d JobDay
		if err := rows.Scan(&d.Date, &d.Done, &d.Failed); err != nil {
			rows.Close()
			s.fail(w, "runner days", err)
			return
		}
		out.Days = append(out.Days, d)
	}
	rows.Close()

	rows, err = s.DB.Query(ctx, `
SELECT j.id, d.name, d.status::text, d.uploaded_by, coalesce(u.display_name, ''), coalesce(d.uploaded_by_admin, ''), coalesce(d.size_bytes, 0),
       j.state::text, j.attempts, coalesce(j.last_error, ''), coalesce(j.locked_by, ''),
       j.created_at, j.started_at, j.finished_at, j.steps
FROM jobs j JOIN demos d ON d.id = j.demo_id LEFT JOIN users u ON u.steamid = d.uploaded_by
ORDER BY j.id DESC LIMIT $1`, intParam(r, "limit", 50, 1, 200))
	if err != nil {
		s.fail(w, "runner jobs", err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var j JobRow
		var uploader *int64
		if err := rows.Scan(&j.ID, &j.Demo, &j.DemoStatus, &uploader, &j.Name, &j.UploaderAdmin, &j.Size, &j.State, &j.Attempts,
			&j.Error, &j.Worker, &j.CreatedAt, &j.StartedAt, &j.FinishedAt, &j.Steps); err != nil {
			s.fail(w, "runner jobs", err)
			return
		}
		j.Uploader = sid(uploader)
		out.Jobs = append(out.Jobs, j)
	}
	if err := rows.Err(); err != nil {
		s.fail(w, "runner jobs", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// retryJob puts a failed job back in the queue as if it had never run: the
// re-queue that used to be an UPDATE typed by hand. Only while the upload is
// still in incoming/, which the bucket keeps for seven days - after that
// there is nothing for the worker to fetch, and the honest answer is to
// upload it again.
func (s *Service) retryJob(w http.ResponseWriter, r *http.Request, by iam.Actor) {
	ctx := r.Context()
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.fail(w, "retry", refuse(iam.Invalid, "a job id is a number"))
		return
	}
	if s.Bucket == nil {
		s.fail(w, "retry", refuse(iam.Conflict, "this server has no bucket keys, so it cannot check the upload is still there to retry"))
		return
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		s.fail(w, "retry", err)
		return
	}
	defer tx.Rollback(ctx)

	var state, demoID, demo string
	err = tx.QueryRow(ctx, `SELECT j.state::text, j.demo_id::text, d.name FROM jobs j JOIN demos d ON d.id = j.demo_id WHERE j.id = $1 FOR UPDATE OF j`, id).
		Scan(&state, &demoID, &demo)
	if errors.Is(err, pgx.ErrNoRows) {
		s.fail(w, "retry", refuse(iam.NotFound, "there is no such job"))
		return
	}
	if err != nil {
		s.fail(w, "retry", err)
		return
	}
	if state != "failed" {
		s.fail(w, "retry", refuse(iam.Conflict, "job "+strconv.FormatInt(id, 10)+" is "+state+"; only a failed job can be retried"))
		return
	}
	there, err := s.Bucket.Exists(ctx, store.IncomingKey(demoID))
	if err != nil {
		s.fail(w, "retry: bucket", err)
		return
	}
	if !there {
		s.fail(w, "retry", refuse(iam.Conflict, "the upload of "+demo+" is no longer in storage (uploads are kept seven days); it has to be uploaded again"))
		return
	}
	if _, err := tx.Exec(ctx, `
UPDATE jobs SET state = 'queued', attempts = 0, last_error = NULL, steps = NULL, started_at = NULL,
                finished_at = NULL, locked_at = NULL, locked_by = NULL, updated_at = now()
WHERE id = $1`, id); err != nil {
		s.fail(w, "retry", err)
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE demos SET status = 'queued' WHERE id = $1::uuid AND status = 'failed'`, demoID); err != nil {
		s.fail(w, "retry", err)
		return
	}
	if err := iam.Audit(ctx, tx, by, "job.retry", "job "+strconv.FormatInt(id, 10), map[string]string{"demo": demo}); err != nil {
		s.fail(w, "retry", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		s.fail(w, "retry", err)
		return
	}
	s.Log.Info("job retried", "job", id, "demo", demo, "by", by.Email)
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "state": "queued"})
}

// maxLog is how much of a job's log is sent: the end, where the failure is.
const maxLog = 256 << 10

// jobLog is the full log of a job's attempt, from the bucket: the latest
// attempt unless ?attempt= names another.
func (s *Service) jobLog(w http.ResponseWriter, r *http.Request, _ iam.Actor) {
	ctx := r.Context()
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.fail(w, "log", refuse(iam.Invalid, "a job id is a number"))
		return
	}
	if s.Bucket == nil {
		s.fail(w, "log", refuse(iam.Conflict, "this server has no bucket keys, so it cannot read job logs"))
		return
	}
	attempt := intParam(r, "attempt", 0, 0, 1000)
	if attempt == 0 {
		if err := s.DB.QueryRow(ctx, `SELECT attempts FROM jobs WHERE id = $1`, id).Scan(&attempt); errors.Is(err, pgx.ErrNoRows) {
			s.fail(w, "log", refuse(iam.NotFound, "there is no such job"))
			return
		} else if err != nil {
			s.fail(w, "log", err)
			return
		}
	}
	if attempt == 0 {
		s.fail(w, "log", refuse(iam.NotFound, "this job has not run yet"))
		return
	}
	body, err := s.Bucket.Get(ctx, store.JobLogKey(id, attempt))
	if errors.Is(err, store.ErrNotFound) {
		s.fail(w, "log", refuse(iam.NotFound, "no log for attempt "+strconv.Itoa(attempt)+" (a worker that died mid-job writes none)"))
		return
	}
	if err != nil {
		s.fail(w, "log", err)
		return
	}
	if len(body) > maxLog {
		body = append([]byte("[... the start is cut; this is the last 256 KB ...]\n"), body[len(body)-maxLog:]...)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(body)
}
