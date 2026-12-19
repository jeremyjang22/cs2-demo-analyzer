package config

import "testing"

func TestCheckAdmin(t *testing.T) {
	site := "https://site.example"
	for _, tc := range []struct {
		name string
		c    Config
		ok   bool
	}{
		{"off", Config{WebOrigin: site}, true},
		{"access", Config{WebOrigin: site, AccessTeam: "t", AccessAud: "a", AdminOrigin: "https://admin.example"}, true},
		{"half of access", Config{WebOrigin: site, AccessTeam: "t", AdminOrigin: "https://admin.example"}, false},
		{"access, nowhere to serve", Config{WebOrigin: site, AccessTeam: "t", AccessAud: "a"}, false},
		{"one origin for both", Config{WebOrigin: site, AccessTeam: "t", AccessAud: "a", AdminOrigin: site}, false},
		{"dev", Config{WebOrigin: "http://localhost:5173", AdminDevEmail: "me@example.com", AdminOrigin: "http://localhost:5174"}, true},
		// The dev stand-in signs everyone in as one admin: never off localhost,
		// and never alongside the real thing.
		{"dev in production", Config{WebOrigin: site, AdminDevEmail: "me@example.com", AdminOrigin: "https://admin.example"}, false},
		{"dev beside access", Config{WebOrigin: site, AdminDevEmail: "me@example.com", AccessTeam: "t", AccessAud: "a", AdminOrigin: "http://localhost:5174"}, false},
	} {
		if err := tc.c.checkAdmin(); (err == nil) != tc.ok {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}
