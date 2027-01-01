package admin

import (
	"context"
	"net/http"
	"slices"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/catalog"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/iam"
)

// ProRow is a pro as the Pros tab lists them: the catalogue entry, and how
// many catalogued games they - and each account - are in, so an account
// typed wrong shows up as one with no games.
type ProRow struct {
	catalog.Pro
	Games    int            `json:"games"`
	Accounts map[string]int `json:"accounts"`
}

// pros is the pro catalogue: who has a section on the site's Pros page.
func (s *Service) pros(w http.ResponseWriter, r *http.Request, _ iam.Actor) {
	ctx := r.Context()
	list, err := catalog.LoadPros(ctx, s.DB)
	if err != nil {
		s.fail(w, "pros", err)
		return
	}
	bySlug, byAccount, err := catalog.ProGames(ctx, s.DB)
	if err != nil {
		s.fail(w, "pros", err)
		return
	}
	out := make([]ProRow, len(list))
	for i, p := range list {
		out[i] = ProRow{Pro: p, Games: bySlug[p.Slug], Accounts: map[string]int{}}
		for _, id := range p.SteamIDs {
			out[i].Accounts[id] = byAccount[id]
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"pros": out, "canEdit": s.Publisher != nil})
}

// proChange is what the dashboard sends to add or change a pro. The slug is
// in the path for a change, and cannot be changed: it is in links and in
// every index entry.
type proChange struct {
	Slug     string   `json:"slug"`
	Name     string   `json:"name"`
	Team     string   `json:"team"`
	SteamIDs []string `json:"steamids"`
}

func (c proChange) pro() catalog.Pro {
	return catalog.Pro{Slug: c.Slug, Name: c.Name, Team: c.Team, SteamIDs: c.SteamIDs}.Tidy()
}

// addPro gives a player a section on the Pros page. Every game any of their
// accounts is already in lands on it with the index this regenerates.
func (s *Service) addPro(w http.ResponseWriter, r *http.Request, by iam.Actor) {
	var c proChange
	if err := readBody(w, r, &c); err != nil {
		s.fail(w, "pro", err)
		return
	}
	p := c.pro()
	s.changePro(w, r, by, http.StatusCreated, func(ctx context.Context, q iam.DB) (string, any, error) {
		tx, err := q.Begin(ctx)
		if err != nil {
			return "", nil, err
		}
		defer tx.Rollback(ctx)
		if err := catalog.AddPro(ctx, tx, p); err != nil {
			return "", nil, err
		}
		detail := map[string]any{"name": p.Name, "team": p.Team, "steamids": p.SteamIDs}
		if err := iam.Audit(ctx, tx, by, "pro.add", p.Slug, detail); err != nil {
			return "", nil, err
		}
		return p.Slug, detail, tx.Commit(ctx)
	})
}

// updatePro changes a pro's name, team and accounts, to exactly what the
// body says.
func (s *Service) updatePro(w http.ResponseWriter, r *http.Request, by iam.Actor) {
	var c proChange
	if err := readBody(w, r, &c); err != nil {
		s.fail(w, "pro", err)
		return
	}
	c.Slug = r.PathValue("slug")
	p := c.pro()
	s.changePro(w, r, by, http.StatusOK, func(ctx context.Context, q iam.DB) (string, any, error) {
		tx, err := q.Begin(ctx)
		if err != nil {
			return "", nil, err
		}
		defer tx.Rollback(ctx)
		before, err := catalog.UpdatePro(ctx, tx, p)
		if err != nil {
			return "", nil, err
		}
		changes := proChanges(before, p)
		if len(changes) == 0 {
			return p.Slug, nil, nil
		}
		if err := iam.Audit(ctx, tx, by, "pro.update", p.Slug, changes); err != nil {
			return "", nil, err
		}
		return p.Slug, changes, tx.Commit(ctx)
	})
}

// removePro takes a pro's section off the Pros page. Their games stay in the
// catalogue, and on the page of any other pro who played in them.
func (s *Service) removePro(w http.ResponseWriter, r *http.Request, by iam.Actor) {
	slug := r.PathValue("slug")
	s.changePro(w, r, by, http.StatusOK, func(ctx context.Context, q iam.DB) (string, any, error) {
		tx, err := q.Begin(ctx)
		if err != nil {
			return "", nil, err
		}
		defer tx.Rollback(ctx)
		before, err := catalog.RemovePro(ctx, tx, slug)
		if err != nil {
			return "", nil, err
		}
		detail := map[string]any{"name": before.Name, "team": before.Team, "steamids": before.SteamIDs}
		if err := iam.Audit(ctx, tx, by, "pro.remove", slug, detail); err != nil {
			return "", nil, err
		}
		return slug, detail, tx.Commit(ctx)
	})
}

// changePro runs one change to the catalogue - written with its audit entry
// in one transaction - and then regenerates the index, which carries the
// catalogue to the site. A change that changes nothing (a nil detail) is
// neither audited nor published.
//
// Refused outright when this server cannot publish: a pro saved here but
// missing from the site until someone runs demo-catalog publish would look
// like the dashboard had not worked.
func (s *Service) changePro(w http.ResponseWriter, r *http.Request, by iam.Actor, status int,
	change func(ctx context.Context, q iam.DB) (slug string, detail any, err error)) {
	ctx := r.Context()
	if s.Publisher == nil {
		s.fail(w, "pro", refuse(iam.Conflict, "this server cannot publish the demo index (it needs the bucket keys), so the pros cannot be changed here"))
		return
	}
	slug, detail, err := change(ctx, s.DB)
	if err != nil {
		s.fail(w, "pro", err)
		return
	}
	if detail == nil {
		writeJSON(w, http.StatusOK, map[string]any{"slug": slug, "changed": false})
		return
	}
	s.Log.Info("pro catalogue changed", "pro", slug, "by", by.Email)
	// Saved either way; the index is a projection of the rows, so a failed
	// publish is fixed by the next one, or `demo-catalog publish`.
	body := map[string]any{"slug": slug, "changed": true}
	if _, err := s.Publisher.Publish(ctx); err != nil {
		s.Log.Error("admin: publish after pro change", "err", err, "pro", slug)
		body["publishError"] = "saved, but the site's index was not regenerated, so the site does not show the change yet: " + err.Error()
	}
	writeJSON(w, status, body)
}

// proChanges is what differs between two entries, field by field, for the
// audit log: [before, after].
func proChanges(a, b catalog.Pro) map[string][2]any {
	out := map[string][2]any{}
	if a.Name != b.Name {
		out["name"] = [2]any{a.Name, b.Name}
	}
	if a.Team != b.Team {
		out["team"] = [2]any{a.Team, b.Team}
	}
	if !slices.Equal(a.SteamIDs, b.SteamIDs) {
		out["steamids"] = [2]any{a.SteamIDs, b.SteamIDs}
	}
	return out
}
