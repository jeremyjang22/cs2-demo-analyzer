package catalog

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/iam"
)

const (
	m0nesy    = "76561198074762801"
	alternate = "76561198999999999"
	stranger  = "76561198230376396"
)

func TestProTidyAndProblems(t *testing.T) {
	p := Pro{Slug: " m0nesy ", Name: " m0NESY ", Team: "  ", SteamIDs: []string{" " + alternate, m0nesy, "", alternate}}.Tidy()
	if p.Slug != "m0nesy" || p.Name != "m0NESY" || p.Team != "" || !slices.Equal(p.SteamIDs, []string{m0nesy, alternate}) {
		t.Errorf("tidied: %+v", p)
	}
	if got := p.Problems(); len(got) != 0 {
		t.Errorf("a good entry: %v", got)
	}

	for _, c := range []struct {
		p    Pro
		want string
	}{
		{Pro{Slug: "M0nesy", Name: "x", SteamIDs: []string{m0nesy}}, "lowercase"},
		{Pro{Slug: "-x", Name: "x", SteamIDs: []string{m0nesy}}, "lowercase"},
		{Pro{Slug: "x", SteamIDs: []string{m0nesy}}, "name"},
		{Pro{Slug: "x", Name: strings.Repeat("n", 65), SteamIDs: []string{m0nesy}}, "name"},
		{Pro{Slug: "x", Name: "x"}, "at least one Steam account"},
		// The 32-bit account id, a profile URL's vanity name, a group.
		{Pro{Slug: "x", Name: "x", SteamIDs: []string{"114497073"}}, "17 digits"},
		{Pro{Slug: "x", Name: "x", SteamIDs: []string{"m0nesy"}}, "17 digits"},
		{Pro{Slug: "x", Name: "x", SteamIDs: []string{"10358279431000000"}}, "17 digits"},
	} {
		got := c.p.Problems()
		if len(got) == 0 || !strings.Contains(got[0], c.want) {
			t.Errorf("%+v: %v, want %q", c.p, got, c.want)
		}
	}
}

func TestProsIn(t *testing.T) {
	pros := ProsOf([]Pro{{Slug: "m0nesy", SteamIDs: []string{m0nesy, alternate}}, {Slug: "zywoo", SteamIDs: []string{"76561198000000001"}}})
	if got := pros.In([]string{stranger, alternate, m0nesy, "76561198000000001"}); !slices.Equal(got, []string{"m0nesy", "zywoo"}) {
		t.Errorf("in: %v", got)
	}
	if got := pros.In(nil); got == nil || len(got) != 0 {
		t.Errorf("none should be an empty list, for the index: %#v", got)
	}
}

func TestProsInTheDatabase(t *testing.T) {
	db, ctx := testDB(t), context.Background()
	if _, err := db.Exec(ctx, `DELETE FROM pros`); err != nil {
		t.Fatal(err)
	}
	change := func(f func(tx pgx.Tx) error) error {
		t.Helper()
		tx, err := db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if err := f(tx); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	kind := func(err error) iam.Kind {
		var e *iam.Error
		if !errors.As(err, &e) {
			t.Fatalf("not a refusal: %v", err)
		}
		return e.Kind
	}

	if err := change(func(tx pgx.Tx) error {
		return AddPro(ctx, tx, Pro{Slug: "m0nesy", Name: "m0NESY", SteamIDs: []string{m0nesy}})
	}); err != nil {
		t.Fatal(err)
	}
	if err := change(func(tx pgx.Tx) error {
		return AddPro(ctx, tx, Pro{Slug: "aleksib", Name: "Aleksib", Team: "NaVi", SteamIDs: []string{"76561198000000001"}})
	}); err != nil {
		t.Fatal(err)
	}
	// Taken slug; an account that is someone else's, said by name.
	err := change(func(tx pgx.Tx) error {
		return AddPro(ctx, tx, Pro{Slug: "m0nesy", Name: "again", SteamIDs: []string{alternate}})
	})
	if kind(err) != iam.Conflict {
		t.Errorf("a taken slug: %v", err)
	}
	err = change(func(tx pgx.Tx) error {
		return AddPro(ctx, tx, Pro{Slug: "other", Name: "Other", SteamIDs: []string{m0nesy}})
	})
	if kind(err) != iam.Conflict || !strings.Contains(err.Error(), "m0NESY's account") {
		t.Errorf("another pro's account: %v", err)
	}
	err = change(func(tx pgx.Tx) error { return AddPro(ctx, tx, Pro{Slug: "other", Name: "Other"}) })
	if kind(err) != iam.Invalid {
		t.Errorf("no account: %v", err)
	}

	// Ordered by name, accounts sorted, team carried.
	list, err := LoadPros(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Slug != "aleksib" || list[0].Team != "NaVi" || list[1].Slug != "m0nesy" {
		t.Errorf("list: %+v", list)
	}

	// A change replaces the accounts and says what they were.
	var before Pro
	if err := change(func(tx pgx.Tx) (err error) {
		before, err = UpdatePro(ctx, tx, Pro{Slug: "m0nesy", Name: "m0NESY", Team: "Falcons", SteamIDs: []string{alternate, m0nesy}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if before.Team != "" || !slices.Equal(before.SteamIDs, []string{m0nesy}) {
		t.Errorf("before: %+v", before)
	}
	after, err := LoadPro(ctx, db, "m0nesy")
	if err != nil || after == nil || after.Team != "Falcons" || !slices.Equal(after.SteamIDs, []string{m0nesy, alternate}) {
		t.Errorf("after: %+v %v", after, err)
	}
	err = change(func(tx pgx.Tx) error {
		_, err := UpdatePro(ctx, tx, Pro{Slug: "nobody", Name: "x", SteamIDs: []string{stranger}})
		return err
	})
	if kind(err) != iam.NotFound {
		t.Errorf("changing nobody: %v", err)
	}

	// Games are counted from the rosters: a single game on the alternate,
	// one on the main account, and a merged payload that does not count.
	for name, summary := range map[string]string{
		"a": `{"games": 1, "ids": ["` + alternate + `", "` + stranger + `"]}`,
		"b": `{"games": 1, "ids": ["` + m0nesy + `"]}`,
		"c": `{"games": 2, "ids": ["` + m0nesy + `"]}`,
		"d": `{"games": 1, "ids": ["` + stranger + `"]}`,
	} {
		if _, err := db.Exec(ctx, `INSERT INTO demos (name, status, summary) VALUES ($1, 'ready', $2)`, name, summary); err != nil {
			t.Fatal(err)
		}
	}
	bySlug, byAccount, err := ProGames(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if bySlug["m0nesy"] != 2 || byAccount[m0nesy] != 1 || byAccount[alternate] != 1 || bySlug["aleksib"] != 0 {
		t.Errorf("games: %v %v", bySlug, byAccount)
	}

	// The index carries the catalogue, and matches the demos against it.
	rows, err := Ready(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	list, _ = LoadPros(ctx, db)
	index, err := Index(rows, list)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(index), `"slug": "aleksib"`) || !strings.Contains(string(index), `"team": "Falcons"`) {
		t.Errorf("index lacks the catalogue:\n%s", index)
	}

	// Removing a pro takes their accounts with them, and nothing else.
	if err := change(func(tx pgx.Tx) error { _, err := RemovePro(ctx, tx, "m0nesy"); return err }); err != nil {
		t.Fatal(err)
	}
	var accounts, demos int
	db.QueryRow(ctx, `SELECT (SELECT count(*) FROM pro_accounts), (SELECT count(*) FROM demos)`).Scan(&accounts, &demos)
	if accounts != 1 || demos != 4 {
		t.Errorf("after removing: %d accounts, %d demos", accounts, demos)
	}
	// Free again, so another pro may have it.
	if err := change(func(tx pgx.Tx) error {
		return AddPro(ctx, tx, Pro{Slug: "other", Name: "Other", SteamIDs: []string{m0nesy}})
	}); err != nil {
		t.Errorf("a freed account: %v", err)
	}
}
