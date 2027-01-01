package iam

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Querier is what both a pool and a transaction can do.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// DB is a Querier that can open a transaction: a pool, or a transaction
// (which opens a savepoint). Every change here is written with its audit
// entry in one transaction.
type DB interface {
	Querier
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Kind is what sort of refusal an Error is, so the API can answer it with
// the right status without this package knowing about HTTP.
type Kind int

const (
	Invalid   Kind = iota // the request makes no sense: 400
	Forbidden             // allowed in general, not this: 403
	NotFound              // 404
	Conflict              // the state forbids it: 409
)

// Error is a refusal, worded for the person who asked.
type Error struct {
	Kind Kind
	Msg  string
}

func (e *Error) Error() string { return e.Msg }

func refuse(k Kind, format string, args ...any) error {
	return &Error{Kind: k, Msg: fmt.Sprintf(format, args...)}
}

var (
	steamIDPattern  = regexp.MustCompile(`^\d{17}$`)
	roleNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	// Deliberately loose: Cloudflare Access has already proved the address
	// is someone's by the time it matters. This only catches a typo that
	// would make a grant nobody can ever use. Kept in step with the CHECK
	// on admins.email.
	emailPattern = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
)

// ParseSteamID reads a 64-bit steamid, the 17 digits Steam shows.
func ParseSteamID(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if !steamIDPattern.MatchString(s) {
		return 0, refuse(Invalid, "%q is not a 64-bit steamid (17 digits)", s)
	}
	return strconv.ParseInt(s, 10, 64)
}

// ParseEmail reads an admin account's address, lowercased: Access reports
// the address as the identity provider spells it, and Ann@x and ann@x are
// one person.
func ParseEmail(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if len(s) > 254 || !emailPattern.MatchString(s) {
		return "", refuse(Invalid, "%q is not an email address", s)
	}
	return s, nil
}

// Actor is who is making a change: an admin account and what it may do, or
// the command line (no email, Root).
type Actor struct {
	Email string
	Perms Set
}

// CommandLine is demo-catalog: whoever holds the database URL.
var CommandLine = Actor{Perms: Root}

func (a Actor) name() *string {
	if a.Email == "" {
		return nil
	}
	return &a.Email
}

// ForAdmin is what an admin account may do now. Asked on every request
// rather than cached, so a revoke takes effect at once on every API
// instance.
func ForAdmin(ctx context.Context, q Querier, email string) (Set, error) {
	return collect(q.Query(ctx, `
SELECT DISTINCT p FROM admin_members m JOIN roles r ON r.name = m.role, unnest(r.permissions) p
WHERE m.email = $1`, strings.ToLower(email)))
}

// ForSteam is what a site account may do now.
func ForSteam(ctx context.Context, q Querier, steamid uint64) (Set, error) {
	return collect(q.Query(ctx, `
SELECT DISTINCT p FROM site_members m JOIN roles r ON r.name = m.role, unnest(r.permissions) p
WHERE m.steamid = $1`, int64(steamid)))
}

func collect(rows pgx.Rows, err error) (Set, error) {
	if err != nil {
		return nil, err
	}
	ps, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	return NewSet(ps...), nil
}

// CanSteam reports whether a site account may do p now. An error is a
// refusal too.
func CanSteam(ctx context.Context, q Querier, steamid uint64, p Permission) (bool, error) {
	s, err := ForSteam(ctx, q, steamid)
	if err != nil {
		return false, err
	}
	return s.Has(p), nil
}

// SteamHolders is every site account that may do p now, as steamid strings,
// sorted: whom the Worker lets through what p guards (catalog.ViewersKey).
func SteamHolders(ctx context.Context, q Querier, p Permission) ([]string, error) {
	rows, err := q.Query(ctx, `
SELECT DISTINCT m.steamid::text FROM site_members m JOIN roles r ON r.name = m.role
WHERE $1 = ANY(r.permissions) ORDER BY 1`, string(p))
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if out == nil {
		out = []string{} // [] in the file, not null: nobody, said plainly
	}
	return out, err
}

// Seen records that an admin account used the dashboard. At most once a
// minute per account, so a page that asks six things at once writes once.
func Seen(ctx context.Context, q Querier, email string) error {
	_, err := q.Exec(ctx, `
UPDATE admins SET last_seen_at = now()
WHERE email = $1 AND (last_seen_at IS NULL OR last_seen_at < now() - interval '1 minute')`, strings.ToLower(email))
	return err
}

// Sync writes Builtins into the roles table: created if missing, and their
// descriptions and permissions put back to what the code says. Run at API
// start, so a permission added in code reaches the built-in roles without a
// migration, and a built-in role edited by hand in the table is put right.
// A built-in role never changes scope: that would strand everyone holding
// it, and the foreign keys refuse it anyway.
func Sync(ctx context.Context, q Querier) error {
	for _, r := range Builtins {
		if _, err := q.Exec(ctx, `
INSERT INTO roles (name, scope, description, permissions, builtin) VALUES ($1, $2, $3, $4, true)
ON CONFLICT (name) DO UPDATE SET description = EXCLUDED.description,
                                 permissions = EXCLUDED.permissions, builtin = true`,
			r.Name, r.Scope, r.Description, r.Permissions); err != nil {
			return fmt.Errorf("sync role %s: %w", r.Name, err)
		}
	}
	return nil
}

// Role is a named set of permissions, for one kind of account.
type Role struct {
	Name        string    `json:"name"`
	Scope       Scope     `json:"scope"`
	Description string    `json:"description"`
	Permissions []string  `json:"permissions"`
	Builtin     bool      `json:"builtin"`
	Members     int       `json:"members"`
	CreatedAt   time.Time `json:"createdAt"`
}

// Roles is every role with how many hold it: built-in first, in the order
// Builtins gives them, then by name.
func Roles(ctx context.Context, q Querier) ([]Role, error) {
	rows, err := q.Query(ctx, `
SELECT r.name, r.scope, r.description, r.permissions, r.builtin,
       (SELECT count(*) FROM admin_members m WHERE m.role = r.name)::int +
       (SELECT count(*) FROM site_members m WHERE m.role = r.name)::int,
       r.created_at
FROM roles r ORDER BY r.builtin DESC, r.name`)
	if err != nil {
		return nil, err
	}
	roles, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Role, error) {
		var r Role
		err := row.Scan(&r.Name, &r.Scope, &r.Description, &r.Permissions, &r.Builtin, &r.Members, &r.CreatedAt)
		return r, err
	})
	// Most powerful first, rather than alphabetically, where admin would
	// come before owner.
	rank := func(name string) int {
		for i, b := range Builtins {
			if b.Name == name {
				return i
			}
		}
		return len(Builtins)
	}
	slices.SortStableFunc(roles, func(a, b Role) int { return rank(a.Name) - rank(b.Name) })
	return roles, err
}

func loadRole(ctx context.Context, q Querier, name string) (*Role, error) {
	var r Role
	err := q.QueryRow(ctx, `SELECT name, scope, description, permissions, builtin FROM roles WHERE name = $1`, name).
		Scan(&r.Name, &r.Scope, &r.Description, &r.Permissions, &r.Builtin)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, refuse(NotFound, "there is no role called %q", name)
	}
	return &r, err
}

// checkRole is what is wrong with a role someone is saving.
func checkRole(r Role) error {
	if !roleNamePattern.MatchString(r.Name) {
		return refuse(Invalid, "a role name is lowercase letters, digits and '-', starting with a letter, at most 32: not %q", r.Name)
	}
	if r.Scope != Admin && r.Scope != Site {
		return refuse(Invalid, "a role is for admin accounts or for site accounts: scope %q is neither", r.Scope)
	}
	for _, p := range r.Permissions {
		if p == Everything {
			return refuse(Invalid, "only the owner role holds every permission")
		}
		switch ScopeOf(p) {
		case "":
			return refuse(Invalid, "there is no permission called %q", p)
		case r.Scope:
		default:
			return refuse(Invalid, "%s is a %s permission, and %s is a %s role", p, ScopeOf(p), r.Name, r.Scope)
		}
	}
	if len([]rune(r.Description)) > 300 {
		return refuse(Invalid, "a description is at most 300 characters")
	}
	return nil
}

func normalise(ps []string) []string {
	out := slices.Clone(ps)
	slices.Sort(out)
	return slices.Compact(out)
}

// covers is whether by may hand out a role's permissions. Only admin roles
// can be a ladder: a site role carries nothing that works on the dashboard,
// so roles.manage or members.manage is enough for those.
func (by Actor) covers(r Role) bool {
	return r.Scope == Site || by.Perms.Covers(r.Permissions)
}

// SaveRole creates a custom role, or changes one. A role's scope is set when
// it is made and never changes; a built-in role cannot be changed at all;
// and nobody can give an admin role permissions they do not hold.
func SaveRole(ctx context.Context, db DB, by Actor, r Role, create bool) error {
	if !by.Perms.Has(ManageRoles) {
		return refuse(Forbidden, "changing roles needs %s", ManageRoles)
	}
	r.Name = strings.TrimSpace(r.Name)
	r.Description = strings.TrimSpace(r.Description)
	r.Permissions = normalise(r.Permissions)
	if IsBuiltin(r.Name) {
		return refuse(Forbidden, "%s is built in; it is defined in the code, not here", r.Name)
	}
	return inTx(ctx, db, func(tx pgx.Tx) error {
		var old *Role
		if !create {
			var err error
			if old, err = loadRole(ctx, tx, r.Name); err != nil {
				return err
			}
			if r.Scope != "" && r.Scope != old.Scope {
				return refuse(Invalid, "%s is a %s role; a role's scope cannot change - make a new role instead", r.Name, old.Scope)
			}
			r.Scope = old.Scope
			// Taking a permission away is handing out less, but it changes
			// what other people hold, so it needs the same cover.
			if !by.covers(*old) {
				return refuse(Forbidden, "%s holds permissions you do not; only someone who holds them can change it", r.Name)
			}
		}
		if err := checkRole(r); err != nil {
			return err
		}
		if !by.covers(r) {
			return refuse(Forbidden, "you cannot give a role permissions you do not hold yourself")
		}
		var tag pgconn.CommandTag
		var err error
		if create {
			tag, err = tx.Exec(ctx, `INSERT INTO roles (name, scope, description, permissions) VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`,
				r.Name, r.Scope, r.Description, r.Permissions)
			if err == nil && tag.RowsAffected() == 0 {
				return refuse(Conflict, "there is already a role called %s", r.Name)
			}
		} else {
			_, err = tx.Exec(ctx, `UPDATE roles SET description = $2, permissions = $3 WHERE name = $1`,
				r.Name, r.Description, r.Permissions)
		}
		if err != nil {
			return err
		}
		action, detail := "role.create", map[string]any{"scope": r.Scope, "permissions": r.Permissions, "description": r.Description}
		if !create {
			action = "role.update"
			detail["was"] = old.Permissions
		}
		return Audit(ctx, tx, by, action, r.Name, detail)
	})
}

// DeleteRole deletes a custom role, and with it every grant of it.
func DeleteRole(ctx context.Context, db DB, by Actor, name string) error {
	if !by.Perms.Has(ManageRoles) {
		return refuse(Forbidden, "changing roles needs %s", ManageRoles)
	}
	if IsBuiltin(name) {
		return refuse(Forbidden, "%s is built in and cannot be deleted", name)
	}
	return inTx(ctx, db, func(tx pgx.Tx) error {
		old, err := loadRole(ctx, tx, name)
		if err != nil {
			return err
		}
		if !by.covers(*old) {
			return refuse(Forbidden, "%s holds permissions you do not; only someone who holds them can delete it", name)
		}
		var members int
		if err := tx.QueryRow(ctx, `
SELECT (SELECT count(*) FROM admin_members WHERE role = $1) + (SELECT count(*) FROM site_members WHERE role = $1)`,
			name).Scan(&members); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM roles WHERE name = $1`, name); err != nil {
			return err
		}
		// An admin account whose only role this was is left with nothing;
		// it goes, as it would on a revoke.
		if _, err := tx.Exec(ctx, `DELETE FROM admins a WHERE NOT EXISTS (SELECT 1 FROM admin_members m WHERE m.email = a.email)`); err != nil {
			return err
		}
		return Audit(ctx, tx, by, "role.delete", name, map[string]any{"scope": old.Scope, "permissions": old.Permissions, "members": members})
	})
}

// roleIn loads a role and refuses it unless it is for scope.
func roleIn(ctx context.Context, q Querier, name string, scope Scope) (*Role, error) {
	r, err := loadRole(ctx, q, name)
	if err != nil {
		return nil, err
	}
	if r.Scope != scope {
		if scope == Site {
			return nil, refuse(Invalid, "%s is an admin role; it goes to an admin account (an email), not a Steam account", name)
		}
		return nil, refuse(Invalid, "%s is a site role; it goes to a Steam account, not an admin account", name)
	}
	return r, nil
}

func checkNote(note string) (string, error) {
	note = strings.TrimSpace(note)
	if len([]rune(note)) > 200 {
		return "", refuse(Invalid, "a note is at most 200 characters")
	}
	return note, nil
}

// GrantSite gives a Steam account a site role, or changes the note on a
// grant it already has. It reports whether the grant is new.
func GrantSite(ctx context.Context, db DB, by Actor, steamid, role, note string) (bool, error) {
	if !by.Perms.Has(ManageMembers) {
		return false, refuse(Forbidden, "granting site roles needs %s", ManageMembers)
	}
	id, err := ParseSteamID(steamid)
	if err != nil {
		return false, err
	}
	if note, err = checkNote(note); err != nil {
		return false, err
	}
	var added bool
	err = inTx(ctx, db, func(tx pgx.Tx) error {
		if _, err := roleIn(ctx, tx, role, Site); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `
INSERT INTO site_members (steamid, role, note, granted_by) VALUES ($1, $2, nullif($3, ''), $4)
ON CONFLICT (steamid, role) DO UPDATE SET note = coalesce(nullif(EXCLUDED.note, ''), site_members.note)
RETURNING xmax = 0`, id, role, note, by.name()).Scan(&added); err != nil {
			return err
		}
		action := "member.grant"
		if !added {
			action = "member.note"
		}
		return Audit(ctx, tx, by, action, steamid, map[string]any{"role": role, "note": note})
	})
	return added, err
}

// RevokeSite takes a site role from a Steam account, reporting whether it
// held it. Their demos stay, and anything they already queued is still
// processed.
func RevokeSite(ctx context.Context, db DB, by Actor, steamid, role string) (bool, error) {
	if !by.Perms.Has(ManageMembers) {
		return false, refuse(Forbidden, "revoking site roles needs %s", ManageMembers)
	}
	id, err := ParseSteamID(steamid)
	if err != nil {
		return false, err
	}
	var removed bool
	err = inTx(ctx, db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM site_members WHERE steamid = $1 AND role = $2`, id, role)
		if err != nil {
			return err
		}
		if removed = tag.RowsAffected() > 0; !removed {
			return nil
		}
		return Audit(ctx, tx, by, "member.revoke", steamid, map[string]any{"role": role})
	})
	return removed, err
}

// GrantAdmin gives an admin account a role, creating the account if this is
// its first. note, if given, replaces the account's note. It reports whether
// the grant is new. The granter must hold every permission the role does.
//
// The account still has to get past Cloudflare Access to use it: Access
// decides who may reach the dashboard at all, and this decides what they
// may do there. docs/admin.md has the two together.
func GrantAdmin(ctx context.Context, db DB, by Actor, email, role, note string) (bool, error) {
	if !by.Perms.Has(ManageAdmins) {
		return false, refuse(Forbidden, "granting admin roles needs %s", ManageAdmins)
	}
	email, err := ParseEmail(email)
	if err != nil {
		return false, err
	}
	if note, err = checkNote(note); err != nil {
		return false, err
	}
	var added bool
	err = inTx(ctx, db, func(tx pgx.Tx) error {
		r, err := roleIn(ctx, tx, role, Admin)
		if err != nil {
			return err
		}
		if !by.covers(*r) {
			return refuse(Forbidden, "you cannot grant %s: it holds permissions you do not", role)
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO admins (email, note, added_by) VALUES ($1, nullif($2, ''), $3)
ON CONFLICT (email) DO UPDATE SET note = coalesce(nullif(EXCLUDED.note, ''), admins.note)`,
			email, note, by.name()); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `
INSERT INTO admin_members (email, role, granted_by) VALUES ($1, $2, $3)
ON CONFLICT (email, role) DO UPDATE SET granted_by = admin_members.granted_by
RETURNING xmax = 0`, email, role, by.name()).Scan(&added); err != nil {
			return err
		}
		action := "admin.grant"
		if !added {
			action = "admin.note"
		}
		return Audit(ctx, tx, by, action, email, map[string]any{"role": role, "note": note})
	})
	return added, err
}

// RevokeAdmin takes a role from an admin account, reporting whether it held
// it; an account left with no role is removed. The last owner cannot be
// removed: there would then be nobody who could grant anything, and getting
// one back would take the command line.
func RevokeAdmin(ctx context.Context, db DB, by Actor, email, role string) (bool, error) {
	if !by.Perms.Has(ManageAdmins) {
		return false, refuse(Forbidden, "revoking admin roles needs %s", ManageAdmins)
	}
	email, err := ParseEmail(email)
	if err != nil {
		return false, err
	}
	var removed bool
	err = inTx(ctx, db, func(tx pgx.Tx) error {
		r, err := roleIn(ctx, tx, role, Admin)
		if err != nil {
			return err
		}
		if !by.covers(*r) {
			return refuse(Forbidden, "you cannot revoke %s: it holds permissions you do not", role)
		}
		if role == Owner {
			// Locks the owners' rows, so two owners removing each other at
			// once cannot both succeed and leave none.
			rows, err := tx.Query(ctx, `SELECT email FROM admin_members WHERE role = $1 FOR UPDATE`, Owner)
			if err != nil {
				return err
			}
			owners, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				return err
			}
			if len(owners) == 1 && owners[0] == email {
				return refuse(Conflict, "%s is the last owner; make someone else an owner first", email)
			}
		}
		tag, err := tx.Exec(ctx, `DELETE FROM admin_members WHERE email = $1 AND role = $2`, email, role)
		if err != nil {
			return err
		}
		if removed = tag.RowsAffected() > 0; !removed {
			return nil
		}
		if _, err := tx.Exec(ctx, `
DELETE FROM admins WHERE email = $1 AND NOT EXISTS (SELECT 1 FROM admin_members WHERE email = $1)`, email); err != nil {
			return err
		}
		return Audit(ctx, tx, by, "admin.revoke", email, map[string]any{"role": role})
	})
	return removed, err
}

// Membership is one role held, as the member lists show it.
type Membership struct {
	Role      string    `json:"role"`
	Note      string    `json:"note,omitempty"`
	GrantedBy string    `json:"grantedBy,omitempty"`
	GrantedAt time.Time `json:"grantedAt"`
}

// SiteMember is a Steam account holding at least one site role, with its
// name if it has ever signed in to the site.
type SiteMember struct {
	SteamID string       `json:"steamid"`
	Name    string       `json:"name,omitempty"`
	Roles   []Membership `json:"roles"`
}

// SiteMembers is every Steam account holding a site role, by name then
// steamid.
func SiteMembers(ctx context.Context, q Querier) ([]SiteMember, error) {
	rows, err := q.Query(ctx, `
SELECT m.steamid, coalesce(u.display_name, ''), m.role, coalesce(m.note, ''), coalesce(m.granted_by, ''), m.granted_at
FROM site_members m LEFT JOIN users u ON u.steamid = m.steamid
ORDER BY lower(coalesce(u.display_name, '')), m.steamid, m.role`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SiteMember{}
	for rows.Next() {
		var id int64
		var name string
		var g Membership
		if err := rows.Scan(&id, &name, &g.Role, &g.Note, &g.GrantedBy, &g.GrantedAt); err != nil {
			return nil, err
		}
		sid := strconv.FormatInt(id, 10)
		if n := len(out); n > 0 && out[n-1].SteamID == sid {
			out[n-1].Roles = append(out[n-1].Roles, g)
			continue
		}
		out = append(out, SiteMember{SteamID: sid, Name: name, Roles: []Membership{g}})
	}
	return out, rows.Err()
}

// AdminAccount is an email holding at least one admin role.
type AdminAccount struct {
	Email    string       `json:"email"`
	Note     string       `json:"note,omitempty"`
	AddedBy  string       `json:"addedBy,omitempty"`
	AddedAt  time.Time    `json:"addedAt"`
	LastSeen *time.Time   `json:"lastSeen,omitempty"`
	Roles    []Membership `json:"roles"`
}

// Admins is every admin account, by address.
func Admins(ctx context.Context, q Querier) ([]AdminAccount, error) {
	rows, err := q.Query(ctx, `
SELECT a.email, coalesce(a.note, ''), coalesce(a.added_by, ''), a.added_at, a.last_seen_at,
       m.role, coalesce(m.granted_by, ''), m.granted_at
FROM admins a JOIN admin_members m ON m.email = a.email
ORDER BY a.email, m.role`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AdminAccount{}
	for rows.Next() {
		var a AdminAccount
		var g Membership
		if err := rows.Scan(&a.Email, &a.Note, &a.AddedBy, &a.AddedAt, &a.LastSeen, &g.Role, &g.GrantedBy, &g.GrantedAt); err != nil {
			return nil, err
		}
		if n := len(out); n > 0 && out[n-1].Email == a.Email {
			out[n-1].Roles = append(out[n-1].Roles, g)
			continue
		}
		a.Roles = []Membership{g}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Audit records a change. Call it inside the change's own transaction.
func Audit(ctx context.Context, q Querier, by Actor, action, target string, detail any) error {
	var raw []byte
	if detail != nil {
		var err error
		if raw, err = json.Marshal(detail); err != nil {
			return err
		}
	}
	_, err := q.Exec(ctx, `INSERT INTO audit_log (actor, action, target, detail) VALUES ($1, $2, $3, $4)`,
		by.name(), action, target, raw)
	return err
}

// Entry is one line of the audit log. Actor is the admin account's email,
// or "" for the command line.
type Entry struct {
	ID     int64           `json:"id"`
	At     time.Time       `json:"at"`
	Actor  string          `json:"actor,omitempty"`
	Action string          `json:"action"`
	Target string          `json:"target"`
	Detail json.RawMessage `json:"detail,omitempty"`
}

// Log is the most recent audit entries, newest first, before the entry with
// id before (0: from the newest).
func Log(ctx context.Context, q Querier, limit int, before int64) ([]Entry, error) {
	rows, err := q.Query(ctx, `
SELECT id, at, coalesce(actor, ''), action, target, detail FROM audit_log
WHERE $2 = 0 OR id < $2
ORDER BY id DESC LIMIT $1`, limit, before)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Entry, error) {
		var e Entry
		var detail []byte
		if err := row.Scan(&e.ID, &e.At, &e.Actor, &e.Action, &e.Target, &detail); err != nil {
			return e, err
		}
		if len(detail) > 0 {
			e.Detail = detail
		}
		return e, nil
	})
}

func inTx(ctx context.Context, db DB, fn func(pgx.Tx) error) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
