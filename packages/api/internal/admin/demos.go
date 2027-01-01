package admin

import (
	"net/http"
	"time"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/catalog"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/iam"
)

// DemoRow is a catalogue row as the dashboard lists it: the declaration, who
// it belongs to, and how much it is looked at.
type DemoRow struct {
	Name         string `json:"name"`
	Status       string `json:"status"`
	Visibility   string `json:"visibility"`
	Owner        string `json:"owner,omitempty"`
	OwnerName    string `json:"ownerName,omitempty"`
	Uploader     string `json:"uploader,omitempty"`
	UploaderName string `json:"uploaderName,omitempty"`
	// The admin account it was uploaded by from the dashboard, instead.
	UploaderAdmin string     `json:"uploaderAdmin,omitempty"`
	Kind          string     `json:"kind,omitempty"`
	Event         string     `json:"event,omitempty"`
	Date          string     `json:"date,omitempty"`
	Title         string     `json:"title,omitempty"`
	Sample        bool       `json:"sample"`
	Map           string     `json:"map,omitempty"`
	Rounds        int        `json:"rounds"`
	Size          int64      `json:"size"`
	CreatedAt     time.Time  `json:"createdAt"`
	ParsedAt      *time.Time `json:"parsedAt,omitempty"`
	Views30d      int        `json:"views30d"`
	Visitors30d   int        `json:"visitors30d"`
}

func (s *Service) demos(w http.ResponseWriter, r *http.Request, _ iam.Actor) {
	rows, err := s.DB.Query(r.Context(), `
SELECT d.name, d.status::text, d.visibility::text, d.owner, coalesce(o.display_name, ''),
       d.uploaded_by, coalesce(u.display_name, ''), coalesce(d.uploaded_by_admin, ''), coalesce(d.kind::text, ''), coalesce(d.event, ''),
       coalesce(d.played_on::text, ''), coalesce(d.title, ''), d.sample,
       coalesce(d.map, d.summary->>'map', ''), coalesce(d.rounds, (d.summary->>'rounds')::int, 0),
       coalesce(d.size_bytes, 0), d.created_at, d.parsed_at, coalesce(v.views, 0), coalesce(v.visitors, 0)
FROM demos d
LEFT JOIN users o ON o.steamid = d.owner
LEFT JOIN users u ON u.steamid = d.uploaded_by
LEFT JOIN (
    SELECT demo, count(*)::int AS views, count(DISTINCT visitor)::int AS visitors FROM events
    WHERE kind = 'view' AND demo IS NOT NULL AND at > now() - interval '30 days' GROUP BY demo
) v ON v.demo = d.name
ORDER BY d.created_at DESC, d.name`)
	if err != nil {
		s.fail(w, "demos", err)
		return
	}
	defer rows.Close()
	out := []DemoRow{}
	for rows.Next() {
		var d DemoRow
		var owner, uploader *int64
		if err := rows.Scan(&d.Name, &d.Status, &d.Visibility, &owner, &d.OwnerName, &uploader, &d.UploaderName, &d.UploaderAdmin,
			&d.Kind, &d.Event, &d.Date, &d.Title, &d.Sample, &d.Map, &d.Rounds, &d.Size, &d.CreatedAt, &d.ParsedAt,
			&d.Views30d, &d.Visitors30d); err != nil {
			s.fail(w, "demos", err)
			return
		}
		d.Owner, d.Uploader = sid(owner), sid(uploader)
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		s.fail(w, "demos", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"demos": out, "canEdit": s.Publisher != nil})
}

// Changes is what differs between two declarations, field by field, for
// the audit log: [before, after].
func Changes(a, b catalog.Demo) map[string][2]any {
	out := map[string][2]any{}
	add := func(k string, x, y any) {
		if x != y {
			out[k] = [2]any{x, y}
		}
	}
	add("visibility", a.Visibility, b.Visibility)
	add("owner", a.Owner, b.Owner)
	add("kind", a.Kind, b.Kind)
	add("event", a.Event, b.Event)
	add("date", a.Date, b.Date)
	add("title", a.Title, b.Title)
	add("sample", a.Sample, b.Sample)
	return out
}

// updateDemo changes a demo's declaration - the same change as
// `demo-catalog set`, with the same rules (catalog.Demo.Problems) - and
// regenerates the index the Worker reads, so the site shows it at once. The
// body is an info.json: what it names changes, what it leaves out stays, and
// an empty string clears.
func (s *Service) updateDemo(w http.ResponseWriter, r *http.Request, by iam.Actor) {
	ctx := r.Context()
	if s.Publisher == nil {
		s.fail(w, "demo", refuse(iam.Conflict, "this server cannot publish the demo index (it needs the bucket keys and pros.json), so demos are changed with demo-catalog set"))
		return
	}
	var info catalog.Info
	if err := readBody(w, r, &info); err != nil {
		s.fail(w, "demo", err)
		return
	}
	name := r.PathValue("name")
	row, err := catalog.Load(ctx, s.DB, name)
	if err != nil {
		s.fail(w, "demo", err)
		return
	}
	if row == nil {
		s.fail(w, "demo", refuse(iam.NotFound, "there is no demo called "+name))
		return
	}
	d := row.Demo
	d.Apply(info)
	if p := d.Problems(); len(p) > 0 {
		s.fail(w, "demo", refuse(iam.Invalid, p[0]))
		return
	}
	changes := Changes(row.Demo, d)
	if len(changes) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"name": name, "changed": false})
		return
	}

	tx, err := s.DB.Begin(ctx)
	if err != nil {
		s.fail(w, "demo", err)
		return
	}
	defer tx.Rollback(ctx)
	if err := catalog.Declare(ctx, tx, d); err != nil {
		s.fail(w, "demo", err)
		return
	}
	if err := iam.Audit(ctx, tx, by, "demo.update", name, changes); err != nil {
		s.fail(w, "demo", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		s.fail(w, "demo", err)
		return
	}
	s.Log.Info("demo declared", "demo", name, "by", by.Email)

	// Saved either way; the index is a projection of the rows, so a failed
	// publish is fixed by publishing again, which any later change or
	// `demo-catalog publish` does.
	body := map[string]any{"name": name, "changed": true, "warning": d.Warning()}
	if _, err := s.Publisher.Publish(ctx); err != nil {
		s.Log.Error("admin: publish after demo change", "err", err, "demo", name)
		body["publishError"] = "saved, but the site's index was not regenerated: " + err.Error()
	}
	writeJSON(w, http.StatusOK, body)
}
