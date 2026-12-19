package cfaccess

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const aud = "4714c1358e65fe4b408ad6d432a5f878f08194bdb4752441fd56faefa9b2b6f2"

// team is a fake Cloudflare team: a key pair, and a server publishing its
// public half where Access publishes its keys.
type team struct {
	key     *rsa.PrivateKey
	kid     string
	fetches atomic.Int32
	srv     *httptest.Server
}

func newTeam(t *testing.T) *team {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tm := &team{key: k, kid: "kid-1"}
	tm.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/cdn-cgi/access/certs" {
			http.NotFound(w, r)
			return
		}
		tm.fetches.Add(1)
		json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kid": tm.kid, "kty": "RSA", "alg": "RS256", "use": "sig",
			"n": b64.EncodeToString(k.N.Bytes()),
			"e": b64.EncodeToString(big.NewInt(int64(k.E)).Bytes()),
		}}})
	}))
	t.Cleanup(tm.srv.Close)
	return tm
}

func (tm *team) verifier() *Verifier {
	return &Verifier{Issuer: tm.srv.URL, Audience: aud, Client: tm.srv.Client()}
}

func (tm *team) sign(t *testing.T, header, claims map[string]any) string {
	t.Helper()
	h, _ := json.Marshal(header)
	c, _ := json.Marshal(claims)
	signed := b64.EncodeToString(h) + "." + b64.EncodeToString(c)
	sum := sha256.Sum256([]byte(signed))
	sig, err := rsa.SignPKCS1v15(rand.Reader, tm.key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return signed + "." + b64.EncodeToString(sig)
}

func (tm *team) good() map[string]any {
	return map[string]any{
		"iss": tm.srv.URL, "aud": []string{aud}, "email": "Owner@Example.com",
		"exp": time.Now().Add(time.Hour).Unix(), "nbf": time.Now().Add(-time.Minute).Unix(), "type": "app",
	}
}

func TestAcceptsAGoodToken(t *testing.T) {
	tm := newTeam(t)
	tok := tm.sign(t, map[string]any{"alg": "RS256", "kid": tm.kid}, tm.good())
	id, err := tm.verifier().Verify(context.Background(), tok)
	if err != nil {
		t.Fatal(err)
	}
	if id.Email != "owner@example.com" {
		t.Errorf("email %q", id.Email)
	}
}

func TestRefusals(t *testing.T) {
	tm := newTeam(t)
	head := map[string]any{"alg": "RS256", "kid": tm.kid}
	with := func(k string, v any) map[string]any {
		c := tm.good()
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}
		return c
	}
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	forged := func() string {
		h, _ := json.Marshal(head)
		c, _ := json.Marshal(tm.good())
		signed := b64.EncodeToString(h) + "." + b64.EncodeToString(c)
		sum := sha256.Sum256([]byte(signed))
		sig, _ := rsa.SignPKCS1v15(rand.Reader, other, crypto.SHA256, sum[:])
		return signed + "." + b64.EncodeToString(sig)
	}()
	unsigned := func() string {
		h, _ := json.Marshal(map[string]any{"alg": "none", "kid": tm.kid})
		c, _ := json.Marshal(tm.good())
		return b64.EncodeToString(h) + "." + b64.EncodeToString(c) + "."
	}()
	edited := func() string {
		parts := strings.Split(tm.sign(t, head, tm.good()), ".")
		c, _ := json.Marshal(with("email", "intruder@example.com"))
		return parts[0] + "." + b64.EncodeToString(c) + "." + parts[2]
	}()

	for name, tok := range map[string]string{
		"another application":  tm.sign(t, head, with("aud", []string{"someone-elses-aud"})),
		"another team":         tm.sign(t, head, with("iss", "https://other.cloudflareaccess.com")),
		"expired":              tm.sign(t, head, with("exp", time.Now().Add(-2*Leeway).Unix())),
		"no expiry":            tm.sign(t, head, with("exp", nil)),
		"not yet valid":        tm.sign(t, head, with("nbf", time.Now().Add(2*Leeway).Unix())),
		"service token":        tm.sign(t, head, with("email", nil)),
		"signed by another":    forged,
		"alg none":             unsigned,
		"claims edited":        edited,
		"HS256":                tm.sign(t, map[string]any{"alg": "HS256", "kid": tm.kid}, tm.good()),
		"not a JWT":            "hello",
		"empty":                "",
		"unknown key":          tm.sign(t, map[string]any{"alg": "RS256", "kid": "kid-unknown"}, tm.good()),
		"aud as a lone string": tm.sign(t, head, with("aud", "someone-elses-aud")),
	} {
		if id, err := tm.verifier().Verify(context.Background(), tok); err == nil {
			t.Errorf("%s: accepted as %q", name, id.Email)
		}
	}
}

// Cloudflare rotates keys: a token naming a new one fetches the set again,
// but junk naming keys that do not exist cannot make every request a fetch.
func TestKeyRotationAndRefetchLimit(t *testing.T) {
	tm := newTeam(t)
	v := tm.verifier()
	head := map[string]any{"alg": "RS256", "kid": tm.kid}
	if _, err := v.Verify(context.Background(), tm.sign(t, head, tm.good())); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		v.Verify(context.Background(), tm.sign(t, map[string]any{"alg": "RS256", "kid": "junk"}, tm.good()))
	}
	if n := tm.fetches.Load(); n != 1 {
		t.Errorf("%d fetches; unknown keys within the gap must not refetch", n)
	}

	// The gap passed, and Cloudflare has rotated to a new key id.
	v.fetched = time.Now().Add(-2 * refetchGap)
	tm.kid = "kid-2"
	if _, err := v.Verify(context.Background(), tm.sign(t, map[string]any{"alg": "RS256", "kid": "kid-2"}, tm.good())); err != nil {
		t.Fatalf("a rotated key was not picked up: %v", err)
	}
}

func TestFromRequest(t *testing.T) {
	tm := newTeam(t)
	r := httptest.NewRequest("GET", "/admin/me", nil)
	if _, err := tm.verifier().FromRequest(r); err != ErrNoToken {
		t.Fatalf("no header: %v", err)
	}
	r.Header.Set(Header, tm.sign(t, map[string]any{"alg": "RS256", "kid": tm.kid}, tm.good()))
	if id, err := tm.verifier().FromRequest(r); err != nil || id.Email != "owner@example.com" {
		t.Fatalf("%+v %v", id, err)
	}
}

func TestIssuer(t *testing.T) {
	for in, want := range map[string]string{
		"myteam":                                 "https://myteam.cloudflareaccess.com",
		"myteam.cloudflareaccess.com":            "https://myteam.cloudflareaccess.com",
		"https://myteam.cloudflareaccess.com/":   "https://myteam.cloudflareaccess.com",
		" https://myteam.cloudflareaccess.com  ": "https://myteam.cloudflareaccess.com",
		"":                                       "",
	} {
		if got := Issuer(in); got != want {
			t.Errorf("Issuer(%q) = %q, want %q", in, got, want)
		}
	}
}
