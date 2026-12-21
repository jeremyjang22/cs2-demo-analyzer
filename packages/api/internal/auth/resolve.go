package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var (
	bareSteamID = regexp.MustCompile(`^\d{17}$`)
	profilePath = regexp.MustCompile(`^/profiles/(\d{17})/?$`)
	vanityPath  = regexp.MustCompile(`^/id/([A-Za-z0-9_-]{2,32})/?$`)
	vanityName  = regexp.MustCompile(`^[A-Za-z0-9_-]{2,32}$`)
)

// ParseAccount reads how a person names a Steam account when adding it: the
// 17-digit steamid, a profile link (steamcommunity.com/profiles/<id>), or a
// custom URL (steamcommunity.com/id/<name>, or the name alone). It returns
// the steamid, or the custom name still to be resolved.
func ParseAccount(input string) (steamid, vanity string, err error) {
	s := strings.TrimSpace(input)
	if bareSteamID.MatchString(s) {
		return s, "", nil
	}
	if strings.Contains(s, "steamcommunity.com") {
		if !strings.Contains(s, "://") {
			s = "https://" + s
		}
		u, perr := url.Parse(s)
		if perr == nil && strings.TrimPrefix(u.Hostname(), "www.") == "steamcommunity.com" {
			if m := profilePath.FindStringSubmatch(u.Path); m != nil {
				return m[1], "", nil
			}
			if m := vanityPath.FindStringSubmatch(u.Path); m != nil {
				return "", m[1], nil
			}
		}
		return "", "", fmt.Errorf("%q is not a Steam profile link", input)
	}
	// All digits is a steamid with one missing or extra, not a custom URL.
	if strings.Trim(s, "0123456789") == "" {
		return "", "", fmt.Errorf("%q: a steamid has 17 digits, not %d", input, len(s))
	}
	if vanityName.MatchString(s) {
		return "", s, nil
	}
	return "", "", fmt.Errorf("%q is not a steamid, a profile link or a custom URL name", input)
}

const vanityURL = "https://api.steampowered.com/ISteamUser/ResolveVanityURL/v1/"

// ResolveVanity asks Steam which account a custom URL name belongs to. Like
// FetchProfile, every error is rebuilt without the request URL, which
// carries the key.
func ResolveVanity(ctx context.Context, client *http.Client, apiKey, name string) (string, error) {
	q := url.Values{"key": {apiKey}, "vanityurl": {name}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, vanityURL+"?"+q.Encode(), nil)
	if err != nil {
		return "", errors.New("steam: could not build the request")
	}
	resp, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return "", fmt.Errorf("steam: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("steam: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<14))
	if err != nil {
		return "", fmt.Errorf("steam: read: %w", err)
	}
	return parseVanity(body, name)
}

// parseVanity reads a ResolveVanityURL answer. success is 1 when found and
// 42 when no account has that name.
func parseVanity(body []byte, name string) (string, error) {
	var r struct {
		Response struct {
			Success int    `json:"success"`
			SteamID string `json:"steamid"`
		} `json:"response"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return "", fmt.Errorf("steam: decode: %w", err)
	}
	if r.Response.Success != 1 || !bareSteamID.MatchString(r.Response.SteamID) {
		return "", fmt.Errorf("no Steam account has the custom URL %q", name)
	}
	return r.Response.SteamID, nil
}
