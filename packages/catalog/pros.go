package catalog

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/iam"
)

// Pro is one entry in the pro catalogue: a section on the site's Pros page.
// The rows are the pros and pro_accounts tables, edited from the dashboard;
// the site reads the list from data/index.json, which Index writes it into
// beside the demos it was matched against, so the two never disagree.
type Pro struct {
	// In the address and in every index entry, so fixed once made.
	Slug string `json:"slug"`
	Name string `json:"name"`
	Team string `json:"team,omitempty"`
	// Every account they play on: pros pug on alternates, and a single
	// steamid would split their games. Sorted.
	SteamIDs []string `json:"steamids"`
}

var (
	proSlugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	steamIDPattern = regexp.MustCompile(`^\d{17}$`)
)

// The 64-bit ids of individual Steam accounts: universe 1, type 1. Anything
// outside is a typo, a group, or the 32-bit form, none of which is in a
// demo's roster.
const (
	firstSteamID = 76561197960265729
	lastSteamID  = 76561202255233023
)

// Tidy is p as it will be stored: fields trimmed, accounts deduplicated and
// sorted.
func (p Pro) Tidy() Pro {
	p.Slug = strings.TrimSpace(p.Slug)
	p.Name = strings.TrimSpace(p.Name)
	p.Team = strings.TrimSpace(p.Team)
	ids := []string{}
	for _, id := range p.SteamIDs {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	p.SteamIDs = ids
	return p
}

// Problems is everything wrong with p as a catalogue entry, worded for
// whoever is typing it in. The table's checks say the same; these say it
// first, and say which field.
func (p Pro) Problems() []string {
	var out []string
	if !proSlugPattern.MatchString(p.Slug) {
		out = append(out, fmt.Sprintf("the slug %q must be lowercase letters, digits and dashes, up to 32, starting with a letter or digit: it goes in the page's address", p.Slug))
	}
	if n := len([]rune(p.Name)); n < 1 || n > 64 {
		out = append(out, "give the pro a name, up to 64 characters")
	}
	if len([]rune(p.Team)) > 64 {
		out = append(out, "the team can be up to 64 characters")
	}
	if len(p.SteamIDs) == 0 {
		out = append(out, "give at least one Steam account: it is how their games are found")
	}
	for _, id := range p.SteamIDs {
		if !validSteamID(id) {
			out = append(out, fmt.Sprintf("%q is not a Steam account's 64-bit id (17 digits, starting 7656119)", id))
		}
	}
	return out
}

func validSteamID(id string) bool {
	if !steamIDPattern.MatchString(id) {
		return false
	}
	n, err := strconv.ParseInt(id, 10, 64)
	return err == nil && n >= firstSteamID && n <= lastSteamID
}

// Pros maps every steamid in the pro catalogue to its pro's slug. Pros play
// on alternates, so one pro has several.
type Pros map[string]string

// ProsOf is the steamid-to-slug map of a catalogue.
func ProsOf(list []Pro) Pros {
	pros := Pros{}
	for _, p := range list {
		for _, id := range p.SteamIDs {
			pros[id] = p.Slug
		}
	}
	return pros
}

// In is the pros among ids: each slug once, sorted.
func (p Pros) In(ids []string) []string {
	out := []string{}
	for _, id := range ids {
		if slug, ok := p[id]; ok && !slices.Contains(out, slug) {
			out = append(out, slug)
		}
	}
	slices.Sort(out)
	return out
}

// LoadPros is the pro catalogue, ordered as the site lists it: by name.
func LoadPros(ctx context.Context, q querier) ([]Pro, error) {
	rows, err := q.Query(ctx, `
SELECT p.slug, p.name, coalesce(p.team, ''),
       coalesce(array_agg(a.steamid::text ORDER BY a.steamid) FILTER (WHERE a.steamid IS NOT NULL), '{}')
FROM pros p LEFT JOIN pro_accounts a ON a.slug = p.slug
GROUP BY p.slug
ORDER BY lower(p.name), p.slug`)
	if err != nil {
		return nil, fmt.Errorf("pro catalogue: %w", err)
	}
	defer rows.Close()
	out := []Pro{}
	for rows.Next() {
		var p Pro
		if err := rows.Scan(&p.Slug, &p.Name, &p.Team, &p.SteamIDs); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// LoadPro is one pro, or nil if there is none by that slug.
func LoadPro(ctx context.Context, q querier, slug string) (*Pro, error) {
	all, err := LoadPros(ctx, q)
	if err != nil {
		return nil, err
	}
	for _, p := range all {
		if p.Slug == slug {
			return &p, nil
		}
	}
	return nil, nil
}

// AddPro puts a new pro in the catalogue. It refuses a slug already taken,
// and an account that is already another pro's.
func AddPro(ctx context.Context, tx pgx.Tx, p Pro) error {
	p = p.Tidy()
	if problems := p.Problems(); len(problems) > 0 {
		return &iam.Error{Kind: iam.Invalid, Msg: problems[0]}
	}
	tag, err := tx.Exec(ctx, `INSERT INTO pros (slug, name, team) VALUES ($1, $2, nullif($3, '')) ON CONFLICT (slug) DO NOTHING`,
		p.Slug, p.Name, p.Team)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return &iam.Error{Kind: iam.Conflict, Msg: fmt.Sprintf("there is already a pro with the slug %s", p.Slug)}
	}
	return setAccounts(ctx, tx, p)
}

// UpdatePro changes a pro's name, team and accounts - all three, to what p
// says - and returns them as they were. The slug is how p is found, and is
// never changed: it is in links and in every index entry.
func UpdatePro(ctx context.Context, tx pgx.Tx, p Pro) (Pro, error) {
	p = p.Tidy()
	before, err := LoadPro(ctx, tx, p.Slug)
	if err != nil {
		return Pro{}, err
	}
	if before == nil {
		return Pro{}, &iam.Error{Kind: iam.NotFound, Msg: "there is no pro " + p.Slug}
	}
	if problems := p.Problems(); len(problems) > 0 {
		return *before, &iam.Error{Kind: iam.Invalid, Msg: problems[0]}
	}
	if _, err := tx.Exec(ctx, `UPDATE pros SET name = $2, team = nullif($3, '') WHERE slug = $1`, p.Slug, p.Name, p.Team); err != nil {
		return *before, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM pro_accounts WHERE slug = $1`, p.Slug); err != nil {
		return *before, err
	}
	return *before, setAccounts(ctx, tx, p)
}

// RemovePro takes a pro out of the catalogue and returns what they were.
// Their games stay: only the section on the Pros page goes.
func RemovePro(ctx context.Context, tx pgx.Tx, slug string) (Pro, error) {
	before, err := LoadPro(ctx, tx, slug)
	if err != nil {
		return Pro{}, err
	}
	if before == nil {
		return Pro{}, &iam.Error{Kind: iam.NotFound, Msg: "there is no pro " + slug}
	}
	_, err = tx.Exec(ctx, `DELETE FROM pros WHERE slug = $1`, slug)
	return *before, err
}

// setAccounts adds p's accounts, refusing one that is another pro's by
// name, rather than as a key clash nobody can act on.
func setAccounts(ctx context.Context, tx pgx.Tx, p Pro) error {
	var taken, owner string
	err := tx.QueryRow(ctx, `
SELECT a.steamid::text, p.name FROM pro_accounts a JOIN pros p ON p.slug = a.slug
WHERE a.steamid::text = ANY($1) AND a.slug <> $2 ORDER BY a.steamid LIMIT 1`, p.SteamIDs, p.Slug).Scan(&taken, &owner)
	if err == nil {
		return &iam.Error{Kind: iam.Conflict, Msg: fmt.Sprintf("%s is already %s's account; take it off them first", taken, owner)}
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	for _, id := range p.SteamIDs {
		if _, err := tx.Exec(ctx, `INSERT INTO pro_accounts (steamid, slug) VALUES ($1::bigint, $2)`, id, p.Slug); err != nil {
			var pg *pgconn.PgError
			if errors.As(err, &pg) && pg.Code == "23505" {
				return &iam.Error{Kind: iam.Conflict, Msg: id + " was just given to another pro; reload and try again"}
			}
			return err
		}
	}
	return nil
}

// ProGames is how many catalogued games each pro played in, by slug, and
// each of their accounts, by steamid: what their page will list, to anyone
// who may see every game. An account with none is usually mistyped. Merged
// payloads are left out, as the Pros page leaves them out.
func ProGames(ctx context.Context, q querier) (bySlug, byAccount map[string]int, err error) {
	const played = `
FROM pro_accounts a
JOIN demos d ON d.status = 'ready'
            AND coalesce((d.summary->>'games')::int, 1) = 1
            AND d.summary->'ids' ? a.steamid::text`
	if bySlug, err = counts(ctx, q, `SELECT a.slug, count(DISTINCT d.id)::int`+played+` GROUP BY a.slug`); err != nil {
		return nil, nil, err
	}
	if byAccount, err = counts(ctx, q, `SELECT a.steamid::text, count(*)::int`+played+` GROUP BY a.steamid`); err != nil {
		return nil, nil, err
	}
	return bySlug, byAccount, nil
}

func counts(ctx context.Context, q querier, sql string) (map[string]int, error) {
	rows, err := q.Query(ctx, sql)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var key string
		var n int
		if err := rows.Scan(&key, &n); err != nil {
			return nil, err
		}
		out[key] = n
	}
	return out, rows.Err()
}
