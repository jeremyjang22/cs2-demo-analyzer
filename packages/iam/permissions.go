// Package iam decides who may do what. There are two kinds of account and
// they never overlap:
//
//   - admin accounts: an email address, signed in to the admin dashboard
//     through Cloudflare Access (packages/admin). They hold admin roles.
//   - site accounts: a Steam account, signed in to the public site. They
//     hold site roles: uploader, and pro-viewer.
//
// A role belongs to one of the two scopes, as does every permission, so an
// admin role can only ever be held by an email and a site role only by a
// steamid. The database enforces the same rule (schema.sql), so a slip in
// this package cannot blur it. Being signed in to the site never counts on
// the dashboard, and the reverse.
//
// Permissions are constants here, not rows, because they are what the code
// checks: a permission the code does not know cannot do anything, so a row
// naming one would only mislead. Roles are rows, so they can be made and
// changed from the dashboard - except the built-in ones, which are defined
// below and rewritten into the database each time the API starts (Sync).
//
// One rule keeps the admin roles from being a ladder: nobody can hand out
// more than they hold. Granting an admin role, or giving one permissions,
// needs every permission involved (Set.Covers). An admin can add observers
// but cannot make an owner, or a role that would amount to one.
package iam

import (
	"slices"
	"sort"
)

// Scope is which kind of account a role or permission is for.
type Scope string

const (
	// Admin: held by email accounts, used on the dashboard.
	Admin Scope = "admin"
	// Site: held by Steam accounts, used on the public site.
	Site Scope = "site"
)

// Permission is one thing the code checks before letting someone do it.
type Permission string

const (
	// ViewDashboard opens the admin dashboard: usage, people, the runner,
	// telemetry and the audit log. Read only.
	ViewDashboard Permission = "dashboard.view"
	// ManageDemos changes any demo's declaration: who may see it, whose it
	// is, what it was.
	ManageDemos Permission = "demos.manage"
	// AddDemos uploads demos from the dashboard, declared as they start:
	// the pros' games, which belong to no site account. Not UploadDemos,
	// which is a site permission - a permission is for one kind of account.
	AddDemos Permission = "demos.add"
	// ManagePros adds, changes and removes the pros the site has a section
	// for, and the Steam accounts each plays on.
	ManagePros Permission = "pros.manage"
	// ManageJobs retries processing that failed.
	ManageJobs Permission = "jobs.manage"
	// ManageMembers grants and revokes site roles on Steam accounts.
	ManageMembers Permission = "members.manage"
	// ManageAdmins adds and removes admin accounts' roles - only roles
	// whose permissions the granter holds.
	ManageAdmins Permission = "admins.manage"
	// ManageRoles creates, changes and deletes the roles that are not built
	// in - admin roles only with permissions the editor holds.
	ManageRoles Permission = "roles.manage"

	// UploadDemos uploads demos through the site. What the uploaders
	// allowlist used to be.
	UploadDemos Permission = "demos.upload"
	// ViewPros sees the demos declared visibility "pros": the pros' games.
	// The Worker checks it, not the API - from the list catalog writes to
	// the bucket (catalog.ViewersKey), since it decides on every payload
	// request and the API may be asleep.
	ViewPros Permission = "pros.view"
)

// Everything is a role permission meaning every admin permission, including
// ones added after the role was granted. The owner role holds it. It never
// stands for a site permission: an owner is an email, and uploads are made
// by Steam accounts.
const Everything = "*"

// Described is a permission with its scope and what it lets someone do, for
// the dashboard.
type Described struct {
	Name        Permission `json:"name"`
	Scope       Scope      `json:"scope"`
	Description string     `json:"description"`
}

// All is every permission the code checks, in the order the dashboard lists
// them.
var All = []Described{
	{ViewDashboard, Admin, "Open the admin dashboard: usage, people, the runner, telemetry and the audit log."},
	{ManageDemos, Admin, "Change any demo's visibility, owner, kind, event, date, title and sample flag."},
	{AddDemos, Admin, "Upload demos from the dashboard - the pros' games - declaring who sees them and what they were."},
	{ManagePros, Admin, "Add, change and remove the pros on the site's Pros page, and the Steam accounts each plays on."},
	{ManageJobs, Admin, "Retry demo processing that failed."},
	{ManageMembers, Admin, "Grant and revoke site roles, such as uploader, on Steam accounts."},
	{ManageAdmins, Admin, "Grant and revoke admin roles on admin accounts, up to the permissions they hold themselves."},
	{ManageRoles, Admin, "Create, change and delete custom roles; admin roles only up to the permissions they hold themselves."},
	{UploadDemos, Site, "Upload demos through the site."},
	{ViewPros, Site, "See the pros' games: every demo whose visibility is pros."},
}

// ScopeOf is the scope of a permission, or "" for one the code does not
// know. Everything is an admin permission.
func ScopeOf(p string) Scope {
	if p == Everything {
		return Admin
	}
	for _, d := range All {
		if string(d.Name) == p {
			return d.Scope
		}
	}
	return ""
}

// Known reports whether p is a permission the code checks, or Everything.
func Known(p string) bool { return ScopeOf(p) != "" }

// Builtin roles. Rewritten into the database by Sync whenever the API starts,
// so changing one is a change here and a deploy, never an edit in the table.
var Builtins = []Role{
	{
		Name:        "owner",
		Scope:       Admin,
		Description: "Everything on the dashboard, including permissions added later. Only an owner can make another owner, and the last one cannot be removed.",
		Permissions: []string{Everything},
	},
	{
		Name:        "admin",
		Scope:       Admin,
		Description: "Runs the site day to day: demos, the pros and uploading their games, failed jobs, who may upload, and other admins up to their own level. Cannot change what roles mean.",
		Permissions: perms(ViewDashboard, ManageDemos, AddDemos, ManagePros, ManageJobs, ManageMembers, ManageAdmins),
	},
	{
		Name:        "observer",
		Scope:       Admin,
		Description: "Looks at the dashboard and changes nothing.",
		Permissions: perms(ViewDashboard),
	},
	{
		Name:        "uploader",
		Scope:       Site,
		Description: "Uploads demos through the site.",
		Permissions: perms(UploadDemos),
	},
	{
		Name:        "pro-viewer",
		Scope:       Site,
		Description: "Sees the pros' games: every demo whose visibility is pros.",
		Permissions: perms(ViewPros),
	},
}

// Owner is the role whose last member cannot be removed.
const Owner = "owner"

func perms(ps ...Permission) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = string(p)
	}
	return out
}

// IsBuiltin reports whether name is one of Builtins.
func IsBuiltin(name string) bool {
	return slices.ContainsFunc(Builtins, func(r Role) bool { return r.Name == name })
}

// Set is what someone may do: the union of their roles' permissions.
type Set map[string]bool

// NewSet is a Set of the given permissions, dropping any the code does not
// know.
func NewSet(ps ...string) Set {
	s := Set{}
	for _, p := range ps {
		if Known(p) {
			s[p] = true
		}
	}
	return s
}

// Root is every admin permission: the command line, which holds the
// database URL and so could do anything anyway.
var Root = Set{Everything: true}

// Has reports whether the set allows p. Everything allows every admin
// permission and no site one.
func (s Set) Has(p Permission) bool {
	return s[string(p)] || s[Everything] && ScopeOf(string(p)) == Admin
}

// Covers reports whether the set holds every permission in ps - whether its
// holder may hand ps to someone else. Everything is covered only by
// Everything: an admin holding every permission there is today still cannot
// make an owner, whose role grows with each new one.
func (s Set) Covers(ps []string) bool {
	if s[Everything] {
		return true
	}
	for _, p := range ps {
		if p == Everything || !s[p] {
			return false
		}
	}
	return true
}

// List is the set's permissions, sorted, for the dashboard. Everything
// expands to every admin permission the code knows, so the page never has
// to understand '*'.
func (s Set) List() []string {
	var out []string
	if s[Everything] {
		for _, d := range All {
			if d.Scope == Admin {
				out = append(out, string(d.Name))
			}
		}
		return out
	}
	for p := range s {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}
