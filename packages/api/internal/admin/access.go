package admin

import (
	"context"
	"net/http"
	"time"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/api/internal/auth"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/iam"
)

// access is everything the Access tab draws: what each permission means, the
// roles, the admin accounts, the Steam accounts holding site roles, and what
// the viewer may change - so the page can leave out the buttons the API
// would refuse.
func (s *Service) access(w http.ResponseWriter, r *http.Request, by iam.Actor) {
	ctx := r.Context()
	roles, err := iam.Roles(ctx, s.DB)
	if err != nil {
		s.fail(w, "roles", err)
		return
	}
	admins, err := iam.Admins(ctx, s.DB)
	if err != nil {
		s.fail(w, "admins", err)
		return
	}
	members, err := iam.SiteMembers(ctx, s.DB)
	if err != nil {
		s.fail(w, "site members", err)
		return
	}
	// Which roles this viewer could grant: the same rules iam applies,
	// worked out here so the page does not reimplement them.
	grantable := []string{}
	for _, role := range roles {
		switch {
		case role.Scope == iam.Admin && by.Perms.Has(iam.ManageAdmins) && by.Perms.Covers(role.Permissions),
			role.Scope == iam.Site && by.Perms.Has(iam.ManageMembers):
			grantable = append(grantable, role.Name)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"permissions": iam.All,
		"roles":       roles,
		"admins":      admins,
		"members":     members,
		"you":         map[string]any{"email": by.Email, "permissions": by.Perms.List(), "grantable": grantable},
	})
}

func ptr[T any](v T) *T { return &v }

type grantBody struct {
	Account string `json:"account"`
	Role    string `json:"role"`
	Note    string `json:"note"`
}

// grantAdmin gives an admin account (an email) an admin role.
func (s *Service) grantAdmin(w http.ResponseWriter, r *http.Request, by iam.Actor) {
	var req grantBody
	if err := readBody(w, r, &req); err != nil {
		s.fail(w, "grant", err)
		return
	}
	added, err := iam.GrantAdmin(r.Context(), s.DB, by, req.Account, req.Role, req.Note)
	if err != nil {
		s.fail(w, "grant", err)
		return
	}
	s.Log.Info("admin role granted", "email", req.Account, "role", req.Role, "by", by.Email, "new", added)
	writeJSON(w, http.StatusOK, map[string]any{"role": req.Role, "added": added})
}

func (s *Service) revokeAdmin(w http.ResponseWriter, r *http.Request, by iam.Actor) {
	email, role := r.PathValue("email"), r.PathValue("role")
	removed, err := iam.RevokeAdmin(r.Context(), s.DB, by, email, role)
	if err != nil {
		s.fail(w, "revoke", err)
		return
	}
	s.Log.Info("admin role revoked", "email", email, "role", role, "by", by.Email, "held", removed)
	writeJSON(w, http.StatusOK, map[string]any{"role": role, "removed": removed})
}

// grantSite gives a Steam account a site role. The account may be named the
// ways people copy it: a steamid, a profile link, or a custom URL (resolved
// through Steam when the server has an API key).
func (s *Service) grantSite(w http.ResponseWriter, r *http.Request, by iam.Actor) {
	var req grantBody
	if err := readBody(w, r, &req); err != nil {
		s.fail(w, "grant", err)
		return
	}
	steamid, err := s.resolve(r.Context(), req.Account)
	if err != nil {
		s.fail(w, "grant", err)
		return
	}
	added, err := iam.GrantSite(r.Context(), s.DB, by, steamid, req.Role, req.Note)
	if err != nil {
		s.fail(w, "grant", err)
		return
	}
	s.Log.Info("site role granted", "steamid", steamid, "role", req.Role, "by", by.Email, "new", added)
	writeJSON(w, http.StatusOK, s.viewersChanged(r.Context(), map[string]any{"steamid": steamid, "role": req.Role, "added": added}))
}

// viewersChanged rewrites the Worker's list of who sees the pros' demos after
// a change to site roles, and adds to body what went wrong if it could not.
// Every site role change does it, not only pro-viewer's: a custom role can
// hold pros.view too, and the list is one query and one small file.
//
// The change itself is saved either way. A failure is said loudly because
// the old list stays in force until the next publish - after a revoke, that
// is someone still let in.
func (s *Service) viewersChanged(ctx context.Context, body map[string]any) map[string]any {
	if s.Publisher == nil {
		body["publishError"] = "saved, but this server cannot write the site's access list (it needs the bucket keys): run demo-catalog publish for it to take effect"
		return body
	}
	if _, err := s.Publisher.PublishViewers(ctx); err != nil {
		s.Log.Error("admin: access list after a site role change", "err", err)
		body["publishError"] = "saved, but the site's access list was not rewritten, so the site still goes by the old one: " + err.Error()
	}
	return body
}

func (s *Service) resolve(ctx context.Context, account string) (string, error) {
	steamid, vanity, err := auth.ParseAccount(account)
	if err != nil {
		return "", refuse(iam.Invalid, err.Error())
	}
	if vanity == "" {
		return steamid, nil
	}
	if s.SteamAPIKey == "" {
		return "", refuse(iam.Invalid, "a custom URL needs the server's STEAM_API_KEY to look up; paste the 17-digit steamid instead")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	steamid, err = auth.ResolveVanity(ctx, auth.DefaultClient, s.SteamAPIKey, vanity)
	if err != nil {
		return "", refuse(iam.Invalid, err.Error())
	}
	return steamid, nil
}

func (s *Service) revokeSite(w http.ResponseWriter, r *http.Request, by iam.Actor) {
	steamid, role := r.PathValue("steamid"), r.PathValue("role")
	removed, err := iam.RevokeSite(r.Context(), s.DB, by, steamid, role)
	if err != nil {
		s.fail(w, "revoke", err)
		return
	}
	s.Log.Info("site role revoked", "steamid", steamid, "role", role, "by", by.Email, "held", removed)
	writeJSON(w, http.StatusOK, s.viewersChanged(r.Context(), map[string]any{"steamid": steamid, "role": role, "removed": removed}))
}

type roleBody struct {
	Name        string    `json:"name"`
	Scope       iam.Scope `json:"scope"`
	Description string    `json:"description"`
	Permissions []string  `json:"permissions"`
}

func (s *Service) createRole(w http.ResponseWriter, r *http.Request, by iam.Actor) {
	var b roleBody
	if err := readBody(w, r, &b); err != nil {
		s.fail(w, "create role", err)
		return
	}
	role := iam.Role{Name: b.Name, Scope: b.Scope, Description: b.Description, Permissions: b.Permissions}
	if err := iam.SaveRole(r.Context(), s.DB, by, role, true); err != nil {
		s.fail(w, "create role", err)
		return
	}
	writeJSON(w, http.StatusCreated, s.viewersChanged(r.Context(), map[string]any{"name": role.Name}))
}

func (s *Service) updateRole(w http.ResponseWriter, r *http.Request, by iam.Actor) {
	var b roleBody
	if err := readBody(w, r, &b); err != nil {
		s.fail(w, "update role", err)
		return
	}
	role := iam.Role{Name: r.PathValue("name"), Scope: b.Scope, Description: b.Description, Permissions: b.Permissions}
	if err := iam.SaveRole(r.Context(), s.DB, by, role, false); err != nil {
		s.fail(w, "update role", err)
		return
	}
	writeJSON(w, http.StatusOK, s.viewersChanged(r.Context(), map[string]any{"name": role.Name}))
}

func (s *Service) deleteRole(w http.ResponseWriter, r *http.Request, by iam.Actor) {
	name := r.PathValue("name")
	if err := iam.DeleteRole(r.Context(), s.DB, by, name); err != nil {
		s.fail(w, "delete role", err)
		return
	}
	writeJSON(w, http.StatusOK, s.viewersChanged(r.Context(), map[string]any{"name": name}))
}

func (s *Service) audit(w http.ResponseWriter, r *http.Request, _ iam.Actor) {
	entries, err := iam.Log(r.Context(), s.DB, 50, int64(intParam(r, "before", 0, 0, 1<<62)))
	if err != nil {
		s.fail(w, "audit", err)
		return
	}
	if entries == nil {
		entries = []iam.Entry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}
