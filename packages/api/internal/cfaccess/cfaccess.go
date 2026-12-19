// Package cfaccess proves who is signed in to the admin dashboard.
//
// The dashboard sits behind Cloudflare Access: nobody reaches it without
// signing in there first, and Cloudflare then adds a signed token (a JWT) to
// every request it lets through, in the Cf-Access-Jwt-Assertion header. The
// dashboard's Worker passes that header on to the API with everything else.
//
// The API must check the token itself rather than trust that a request came
// through Access. Its Northflank hostname is public, so anyone can call it
// directly, and a header is just text. What they cannot do is sign a token
// with Cloudflare's key. So every admin request is verified here: RS256
// against the team's published keys, for this application (aud), from this
// team (iss), and not expired.
//
// Written on the standard library rather than a JWT package because the
// shape is fixed - one algorithm, one issuer - and a general library's
// flexibility (alg negotiation above all) is where JWT bugs live.
package cfaccess

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Header is where Cloudflare puts the token on each request it lets through.
const Header = "Cf-Access-Jwt-Assertion"

// ErrNoToken means the request did not come through Access at all.
var ErrNoToken = errors.New("no Cloudflare Access token on the request")

// Identity is who signed in.
type Identity struct {
	// Email is the address the identity provider vouched for, lowercased.
	Email string
}

// Verifier checks Access tokens for one application.
type Verifier struct {
	// Issuer is the team domain, https://<team>.cloudflareaccess.com.
	Issuer string
	// Audience is the application's AUD tag, from its Overview page in the
	// Zero Trust dashboard. It is what stops a token for another Access
	// application on the same team being accepted here.
	Audience string
	Client   *http.Client
	// Now is the clock; nil is time.Now.
	Now func() time.Time

	mu      sync.Mutex
	keys    map[string]*rsa.PublicKey
	fetched time.Time
}

// Leeway is how far apart Cloudflare's clock and this server's may be.
const Leeway = time.Minute

// Key lifetimes. Cloudflare rotates its signing keys every six weeks and
// publishes the next one in advance, so a day-old copy is still good. A
// token naming a key not in the copy triggers a fetch at once - but not
// more than one per refetchGap, so a stream of junk tokens cannot make this
// server hammer Cloudflare.
const (
	keysMaxAge = 24 * time.Hour
	refetchGap = 30 * time.Second
)

// FromRequest verifies the token on r.
func (v *Verifier) FromRequest(r *http.Request) (Identity, error) {
	raw := r.Header.Get(Header)
	if raw == "" {
		return Identity{}, ErrNoToken
	}
	return v.Verify(r.Context(), raw)
}

// Verify checks one token and says whose it is.
func (v *Verifier) Verify(ctx context.Context, raw string) (Identity, error) {
	t, err := parse(raw)
	if err != nil {
		return Identity{}, err
	}
	key, err := v.key(ctx, t.kid)
	if err != nil {
		return Identity{}, err
	}
	if err := t.verify(key); err != nil {
		return Identity{}, err
	}
	now := time.Now
	if v.Now != nil {
		now = v.Now
	}
	return t.claims.check(v.Issuer, v.Audience, now())
}

// token is a parsed, not yet verified, JWT.
type token struct {
	kid    string
	signed string // header.payload, the bytes the signature covers
	sig    []byte
	claims claims
}

type claims struct {
	Issuer   string   `json:"iss"`
	Audience audience `json:"aud"`
	Email    string   `json:"email"`
	Expires  int64    `json:"exp"`
	NotYet   int64    `json:"nbf"`
}

// audience is "aud", which the JWT spec allows as one string or a list;
// Access sends a list.
type audience []string

func (a *audience) UnmarshalJSON(b []byte) error {
	var one string
	if err := json.Unmarshal(b, &one); err == nil {
		*a = audience{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*a = many
	return nil
}

var b64 = base64.RawURLEncoding

func parse(raw string) (*token, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return nil, errors.New("not a JWT")
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := decode(parts[0], &header); err != nil {
		return nil, fmt.Errorf("token header: %w", err)
	}
	// The one algorithm Access signs with, fixed here and never read from
	// the token's say-so: "alg": "none" and HS256-with-the-public-key are
	// the classic forgeries, and both start by letting the token choose.
	if header.Alg != "RS256" {
		return nil, fmt.Errorf("token algorithm %q, not RS256", header.Alg)
	}
	t := &token{kid: header.Kid, signed: parts[0] + "." + parts[1]}
	if err := decode(parts[1], &t.claims); err != nil {
		return nil, fmt.Errorf("token claims: %w", err)
	}
	var err error
	if t.sig, err = b64.DecodeString(parts[2]); err != nil {
		return nil, errors.New("token signature is not base64url")
	}
	return t, nil
}

func decode(part string, v any) error {
	raw, err := b64.DecodeString(part)
	if err != nil {
		return errors.New("not base64url")
	}
	return json.Unmarshal(raw, v)
}

func (t *token) verify(key *rsa.PublicKey) error {
	sum := sha256.Sum256([]byte(t.signed))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], t.sig); err != nil {
		return errors.New("token signature does not verify")
	}
	return nil
}

func (c claims) check(issuer, aud string, now time.Time) (Identity, error) {
	if c.Issuer != issuer {
		return Identity{}, fmt.Errorf("token issued by %q, not %q", c.Issuer, issuer)
	}
	found := false
	for _, a := range c.Audience {
		found = found || a == aud
	}
	if !found {
		return Identity{}, errors.New("token is for another Access application")
	}
	if c.Expires == 0 || now.After(time.Unix(c.Expires, 0).Add(Leeway)) {
		return Identity{}, errors.New("token has expired")
	}
	if c.NotYet != 0 && now.Add(Leeway).Before(time.Unix(c.NotYet, 0)) {
		return Identity{}, errors.New("token is not valid yet")
	}
	// A service token (a machine, not a person) carries no email; the
	// dashboard has no use for one.
	email := strings.ToLower(strings.TrimSpace(c.Email))
	if email == "" {
		return Identity{}, errors.New("token names no email; service tokens cannot use the dashboard")
	}
	return Identity{Email: email}, nil
}

// key is the public key a token names, from the cached set or a fresh one.
func (v *Verifier) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if k, ok := v.keys[kid]; ok && time.Since(v.fetched) < keysMaxAge {
		return k, nil
	}
	if time.Since(v.fetched) < refetchGap {
		return nil, fmt.Errorf("token signed by unknown key %q", kid)
	}
	keys, err := v.fetch(ctx)
	if err != nil {
		// Keep a stale set rather than none: a Cloudflare hiccup should not
		// sign every admin out, and a stale key is still Cloudflare's.
		if k, ok := v.keys[kid]; ok {
			return k, nil
		}
		return nil, err
	}
	v.keys, v.fetched = keys, time.Now()
	if k, ok := keys[kid]; ok {
		return k, nil
	}
	return nil, fmt.Errorf("token signed by unknown key %q", kid)
}

func (v *Verifier) fetch(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.Issuer+"/cdn-cgi/access/certs", nil)
	if err != nil {
		return nil, err
	}
	client := v.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch Access keys: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch Access keys: %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, err
	}
	return parseKeys(body)
}

// parseKeys reads a JWKS document: the RSA signing keys, by kid.
func parseKeys(body []byte) (map[string]*rsa.PublicKey, error) {
	var doc struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("Access keys: %w", err)
	}
	out := map[string]*rsa.PublicKey{}
	for _, k := range doc.Keys {
		if k.Kty != "RSA" {
			continue
		}
		n, err1 := b64.DecodeString(k.N)
		e, err2 := b64.DecodeString(k.E)
		if err1 != nil || err2 != nil || len(e) > 4 {
			continue
		}
		out[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	if len(out) == 0 {
		return nil, errors.New("Access published no RSA keys")
	}
	return out, nil
}

// Issuer turns what someone pastes - "myteam", "myteam.cloudflareaccess.com"
// or the full URL - into the issuer a token carries.
func Issuer(team string) string {
	team = strings.TrimSuffix(strings.TrimSpace(team), "/")
	team = strings.TrimPrefix(strings.TrimPrefix(team, "https://"), "http://")
	if team == "" {
		return ""
	}
	if !strings.Contains(team, ".") {
		team += ".cloudflareaccess.com"
	}
	return "https://" + team
}
