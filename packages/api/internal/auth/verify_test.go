package auth

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"
)

// An assertion issued for one callback is refused at another before Steam
// is ever asked - the client here would fail the test if it were used.
func TestVerifyRefusesAnotherCallbacksAssertion(t *testing.T) {
	never := &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		t.Fatal("Steam was contacted for an assertion meant for another callback")
		return nil, errors.New("unreachable")
	})}
	params := url.Values{
		"openid.mode":       {"id_res"},
		"openid.return_to":  {"https://elsewhere.example/api/auth/steam/callback"},
		"openid.claimed_id": {"https://steamcommunity.com/openid/id/76561198230376396"},
	}
	if _, err := Verify(context.Background(), never, params, "https://site.example/api/auth/steam/callback"); err == nil {
		t.Fatal("an assertion for another site signed in here")
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
