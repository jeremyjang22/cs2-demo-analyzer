package auth

import "testing"

func TestParseAccount(t *testing.T) {
	for _, tc := range []struct{ in, id, vanity string }{
		{"76561198230376396", "76561198230376396", ""},
		{"  76561198230376396 ", "76561198230376396", ""},
		{"https://steamcommunity.com/profiles/76561198230376396/", "76561198230376396", ""},
		{"steamcommunity.com/profiles/76561198230376396", "76561198230376396", ""},
		{"https://steamcommunity.com/id/m0NESY", "", "m0NESY"},
		{"http://www.steamcommunity.com/id/some_one/", "", "some_one"},
		{"m0NESY", "", "m0NESY"},
	} {
		id, vanity, err := ParseAccount(tc.in)
		if err != nil || id != tc.id || vanity != tc.vanity {
			t.Errorf("ParseAccount(%q) = %q, %q, %v", tc.in, id, vanity, err)
		}
	}
	for _, bad := range []string{"", "7656119823037639", "https://evil.com/profiles/76561198230376396", "https://steamcommunity.com/groups/x", "a b"} {
		if _, _, err := ParseAccount(bad); err == nil {
			t.Errorf("ParseAccount(%q) accepted", bad)
		}
	}
}

func TestParseVanity(t *testing.T) {
	id, err := parseVanity([]byte(`{"response":{"steamid":"76561198230376396","success":1}}`), "x")
	if err != nil || id != "76561198230376396" {
		t.Fatalf("%q %v", id, err)
	}
	if _, err := parseVanity([]byte(`{"response":{"success":42,"message":"No match"}}`), "x"); err == nil {
		t.Fatal("no match resolved")
	}
}
