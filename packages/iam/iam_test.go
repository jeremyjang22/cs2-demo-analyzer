package iam

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestSetHasAndCovers(t *testing.T) {
	admin := NewSet(Builtins[1].Permissions...)
	if !admin.Has(ManageAdmins) || admin.Has(ManageRoles) {
		t.Fatalf("admin: %v", admin.List())
	}
	if !admin.Covers([]string{"dashboard.view"}) {
		t.Error("an admin should be able to add observers")
	}
	if admin.Covers([]string{Everything}) {
		t.Error("an admin must not be able to make an owner")
	}
	if admin.Covers([]string{"roles.manage"}) {
		t.Error("an admin must not hand out roles.manage, which it does not hold")
	}
	// Holding every permission there is today is still not Everything: the
	// owner role grows with each new one.
	var every []string
	for _, d := range All {
		every = append(every, string(d.Name))
	}
	if NewSet(every...).Covers([]string{Everything}) {
		t.Error("every listed permission must not cover '*'")
	}
	if !Root.Has(ManageRoles) || !Root.Covers([]string{Everything}) {
		t.Error("the command line can do anything on the dashboard")
	}
}

// '*' is every ADMIN permission. An owner is an email; uploading is done by
// a Steam account, and '*' must not quietly mean it.
func TestEverythingIsAdminOnly(t *testing.T) {
	if Root.Has(UploadDemos) {
		t.Error("'*' grants a site permission")
	}
	if slices.Contains(Root.List(), string(UploadDemos)) {
		t.Errorf("'*' lists a site permission: %v", Root.List())
	}
	if !NewSet("demos.upload").Has(UploadDemos) {
		t.Error("the uploader permission does not work on its own")
	}
}

func TestNewSetDropsUnknown(t *testing.T) {
	s := NewSet("demos.upload", "launch.missiles")
	if len(s) != 1 || !s.Has(UploadDemos) {
		t.Fatalf("got %v", s)
	}
}

func TestBuiltinsAreValid(t *testing.T) {
	for _, r := range Builtins {
		if !roleNamePattern.MatchString(r.Name) {
			t.Errorf("%s: bad name", r.Name)
		}
		for _, p := range r.Permissions {
			if ScopeOf(p) != r.Scope {
				t.Errorf("%s (%s) holds %s, a %q permission", r.Name, r.Scope, p, ScopeOf(p))
			}
		}
	}
}

func TestCheckRole(t *testing.T) {
	for _, tc := range []struct {
		r  Role
		ok bool
	}{
		{Role{Name: "clip-editor", Scope: Admin, Permissions: []string{"demos.manage"}}, true},
		{Role{Name: "trusted", Scope: Site, Permissions: []string{"demos.upload"}}, true},
		{Role{Name: "Clip", Scope: Admin}, false},
		{Role{Name: "x", Scope: Admin, Permissions: []string{"*"}}, false},
		{Role{Name: "x", Scope: Admin, Permissions: []string{"nope"}}, false},
		{Role{Name: "x", Permissions: nil}, false},
		// The point of scopes: no role mixes the two kinds of account.
		{Role{Name: "x", Scope: Admin, Permissions: []string{"demos.upload"}}, false},
		{Role{Name: "x", Scope: Site, Permissions: []string{"dashboard.view"}}, false},
	} {
		if err := checkRole(tc.r); (err == nil) != tc.ok {
			t.Errorf("%+v: err %v", tc.r, err)
		}
	}
}

func TestParseEmail(t *testing.T) {
	if got, err := ParseEmail("  Ann@Example.COM "); err != nil || got != "ann@example.com" {
		t.Errorf("got %q, %v", got, err)
	}
	for _, bad := range []string{"", "ann", "ann@", "@x.com", "ann@example", "a b@x.com", "76561198230376396"} {
		if _, err := ParseEmail(bad); err == nil {
			t.Errorf("%q was taken for an email", bad)
		}
	}
}

// Against a migrated THROWAWAY database (TEST_DATABASE_URL): it deletes every
// role grant, admin account and custom role.
func testDB(t *testing.T) *pgxpool.Pool {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL to a migrated throwaway database")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	for _, q := range []string{`DELETE FROM site_members`, `DELETE FROM admins`, `DELETE FROM roles WHERE NOT builtin`, `DELETE FROM audit_log`} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := Sync(ctx, pool); err != nil {
		t.Fatal(err)
	}
	return pool
}

const (
	ownerEmail = "owner@example.com"
	adminEmail = "admin@example.com"
	guestEmail = "guest@example.com"
	playerID   = "76561198000000002"
)

func kindOf(err error) Kind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return -1
}

func TestGrantRevokeAndEscalation(t *testing.T) {
	db, ctx := testDB(t), context.Background()

	// The first owner comes from the command line.
	if added, err := GrantAdmin(ctx, db, CommandLine, "Owner@Example.com", Owner, "runs it"); err != nil || !added {
		t.Fatalf("grant owner: %v %v", added, err)
	}
	owner := actorFor(t, db, ownerEmail)
	if _, err := GrantAdmin(ctx, db, owner, adminEmail, "admin", ""); err != nil {
		t.Fatal(err)
	}
	admin := actorFor(t, db, adminEmail)

	if _, err := GrantSite(ctx, db, admin, playerID, "uploader", "a friend"); err != nil {
		t.Fatalf("an admin makes uploaders: %v", err)
	}
	if ok, _ := CanSteam(ctx, db, mustID(playerID), UploadDemos); !ok {
		t.Fatal("the uploader cannot upload")
	}
	// The Worker's list of who sees the pros' games: nobody until granted,
	// then exactly the holder, and never an uploader for being one.
	if got, err := SteamHolders(ctx, db, ViewPros); err != nil || len(got) != 0 {
		t.Fatalf("pro viewers before any grant: %v %v", got, err)
	}
	if _, err := GrantSite(ctx, db, admin, playerID, "pro-viewer", ""); err != nil {
		t.Fatalf("an admin makes pro viewers: %v", err)
	}
	if got, err := SteamHolders(ctx, db, ViewPros); err != nil || len(got) != 1 || got[0] != playerID {
		t.Fatalf("pro viewers after the grant: %v %v", got, err)
	}
	if _, err := RevokeSite(ctx, db, admin, playerID, "pro-viewer"); err != nil {
		t.Fatal(err)
	}
	if _, err := GrantAdmin(ctx, db, admin, guestEmail, "observer", ""); err != nil {
		t.Fatalf("an admin adds observers: %v", err)
	}
	if _, err := GrantAdmin(ctx, db, admin, guestEmail, Owner, ""); kindOf(err) != Forbidden {
		t.Fatalf("an admin made an owner: %v", err)
	}
	if _, err := RevokeAdmin(ctx, db, admin, ownerEmail, Owner); kindOf(err) != Forbidden {
		t.Fatalf("an admin removed an owner: %v", err)
	}
	observer := actorFor(t, db, guestEmail)
	if _, err := GrantSite(ctx, db, observer, playerID, "uploader", ""); kindOf(err) != Forbidden {
		t.Fatalf("an observer granted a role: %v", err)
	}

	// The two kinds of account do not mix, in either direction.
	if _, err := GrantSite(ctx, db, owner, playerID, "admin", ""); kindOf(err) != Invalid {
		t.Fatalf("a Steam account was made an admin: %v", err)
	}
	if _, err := GrantAdmin(ctx, db, owner, guestEmail, "uploader", ""); kindOf(err) != Invalid {
		t.Fatalf("an email was made an uploader: %v", err)
	}
	if _, err := GrantSite(ctx, db, owner, ownerEmail, "uploader", ""); kindOf(err) != Invalid {
		t.Fatalf("an email was taken for a steamid: %v", err)
	}
	// ...and the database refuses it even when the code is bypassed.
	if _, err := db.Exec(ctx, `INSERT INTO site_members (steamid, role) VALUES ($1, 'owner')`, mustID(playerID)); err == nil {
		t.Fatal("the database let a Steam account hold an admin role")
	}
	if set, _ := ForSteam(ctx, db, mustID(playerID)); set.Has(ViewDashboard) {
		t.Fatal("a Steam account can open the dashboard")
	}

	// The last owner stays.
	if _, err := RevokeAdmin(ctx, db, owner, ownerEmail, Owner); kindOf(err) != Conflict {
		t.Fatalf("removed the last owner: %v", err)
	}
	if _, err := GrantAdmin(ctx, db, owner, adminEmail, Owner, ""); err != nil {
		t.Fatal(err)
	}
	if removed, err := RevokeAdmin(ctx, db, owner, ownerEmail, Owner); err != nil || !removed {
		t.Fatalf("with two owners, one can go: %v %v", removed, err)
	}
	// Its last role gone, the account goes with it.
	var left int
	db.QueryRow(ctx, `SELECT count(*) FROM admins WHERE email = $1`, ownerEmail).Scan(&left)
	if left != 0 {
		t.Fatal("an admin account with no role is still listed")
	}

	if removed, err := RevokeSite(ctx, db, admin, playerID, "uploader"); err != nil || !removed {
		t.Fatalf("revoke uploader: %v %v", removed, err)
	}
	if ok, _ := CanSteam(ctx, db, mustID(playerID), UploadDemos); ok {
		t.Fatal("a revoked uploader can still upload")
	}

	log, err := Log(ctx, db, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	var actions []string
	for _, e := range log {
		actions = append(actions, e.Action)
	}
	// newest first; the pro-viewer grant and revoke sit above the uploader grant
	want := []string{"member.revoke", "admin.revoke", "admin.grant", "admin.grant", "member.revoke", "member.grant", "member.grant", "admin.grant", "admin.grant"}
	if !slices.Equal(actions, want) {
		t.Fatalf("audit log %v, want %v (refusals write nothing)", actions, want)
	}
	if log[len(log)-1].Actor != "" {
		t.Errorf("the command line's grant names an actor: %q", log[len(log)-1].Actor)
	}
	if log[0].Actor != adminEmail {
		t.Errorf("the revoke is credited to %q", log[0].Actor)
	}
}

func TestCustomRoles(t *testing.T) {
	db, ctx := testDB(t), context.Background()
	if _, err := GrantAdmin(ctx, db, CommandLine, ownerEmail, Owner, ""); err != nil {
		t.Fatal(err)
	}
	owner := actorFor(t, db, ownerEmail)

	r := Role{Name: "curator", Scope: Admin, Description: "Edits demos", Permissions: []string{"demos.manage", "dashboard.view", "demos.manage"}}
	if err := SaveRole(ctx, db, owner, r, true); err != nil {
		t.Fatal(err)
	}
	if err := SaveRole(ctx, db, owner, r, true); kindOf(err) != Conflict {
		t.Fatalf("created twice: %v", err)
	}
	if err := SaveRole(ctx, db, owner, Role{Name: "admin"}, false); kindOf(err) != Forbidden {
		t.Fatalf("edited a built-in role: %v", err)
	}
	if err := SaveRole(ctx, db, owner, Role{Name: "curator", Scope: Site}, false); kindOf(err) != Invalid {
		t.Fatalf("changed a role's scope: %v", err)
	}
	// Someone with roles.manage but not jobs.manage cannot add jobs.manage.
	editor := Actor{Email: "e@example.com", Perms: NewSet("roles.manage", "demos.manage", "dashboard.view")}
	r.Permissions = []string{"demos.manage", "jobs.manage"}
	if err := SaveRole(ctx, db, editor, r, false); kindOf(err) != Forbidden {
		t.Fatalf("escalated through a role: %v", err)
	}
	// A site role carries nothing that works on the dashboard, so it needs
	// no cover.
	if err := SaveRole(ctx, db, editor, Role{Name: "trusted", Scope: Site, Permissions: []string{"demos.upload"}}, true); err != nil {
		t.Fatalf("make a site role: %v", err)
	}

	if _, err := GrantAdmin(ctx, db, owner, guestEmail, "curator", ""); err != nil {
		t.Fatal(err)
	}
	set, _ := ForAdmin(ctx, db, guestEmail)
	if !set.Has(ViewDashboard) || !set.Has(ManageDemos) || set.Has(ManageJobs) {
		t.Fatalf("curator holds %v", set.List())
	}
	roles, _ := Roles(ctx, db)
	var found bool
	for _, x := range roles {
		if x.Name == "curator" {
			found = true
			if x.Members != 1 || x.Scope != Admin || !slices.Equal(x.Permissions, []string{"dashboard.view", "demos.manage"}) {
				t.Fatalf("curator: %+v", x)
			}
		}
	}
	if !found {
		t.Fatal("curator not listed")
	}

	if err := DeleteRole(ctx, db, owner, "curator"); err != nil {
		t.Fatal(err)
	}
	if set, _ := ForAdmin(ctx, db, guestEmail); len(set) != 0 {
		t.Fatalf("a deleted role still grants %v", set.List())
	}
	if admins, _ := Admins(ctx, db); len(admins) != 1 {
		t.Fatalf("an account whose only role was deleted is still listed: %+v", admins)
	}
	if err := DeleteRole(ctx, db, owner, Owner); kindOf(err) != Forbidden {
		t.Fatalf("deleted the owner role: %v", err)
	}
}

func TestSyncRestoresBuiltins(t *testing.T) {
	db, ctx := testDB(t), context.Background()
	if _, err := db.Exec(ctx, `UPDATE roles SET permissions = '{*}' WHERE name = 'uploader'`); err != nil {
		t.Fatal(err)
	}
	if err := Sync(ctx, db); err != nil {
		t.Fatal(err)
	}
	var ps []string
	if err := db.QueryRow(ctx, `SELECT permissions FROM roles WHERE name = 'uploader'`).Scan(&ps); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ps, []string{"demos.upload"}) {
		t.Fatalf("uploader holds %v after Sync", ps)
	}
}

func actorFor(t *testing.T, db *pgxpool.Pool, email string) Actor {
	t.Helper()
	set, err := ForAdmin(context.Background(), db, email)
	if err != nil {
		t.Fatal(err)
	}
	return Actor{Email: email, Perms: set}
}

func mustID(s string) uint64 {
	n, err := ParseSteamID(s)
	if err != nil {
		panic(err)
	}
	return uint64(n)
}
