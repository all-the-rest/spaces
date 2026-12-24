package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func workspacesWithAncestors(t *testing.T, ancestors ...string) string {
	t.Helper()
	ws := []map[string]any{{"id": "test", "frame_ancestors": ancestors}}
	b, err := json.Marshal(ws)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestFrameAncestorsValidation(t *testing.T) {
	t.Run("valid https origins and normalization", func(t *testing.T) {
		t.Setenv("SPACES_DEV", "")
		t.Setenv("SPACES_WORKSPACES", workspacesWithAncestors(t,
			"HTTPS://Parent.Example", "https://OTHER.Example:8443", "https://[::1]:9443"))
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"https://parent.example", "https://other.example:8443", "https://[::1]:9443"}
		got := cfg.Workspaces[0].FrameAncestors
		if len(got) != len(want) {
			t.Fatalf("frame_ancestors = %v, want %v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("frame_ancestors[%d] = %q, want %q", i, got[i], want[i])
			}
		}
	})

	t.Run("dev accepts http origins", func(t *testing.T) {
		t.Setenv("SPACES_DEV", "true")
		t.Setenv("SPACES_WORKSPACES", workspacesWithAncestors(t, "HTTP://LOCALHOST:8080"))
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if got := cfg.Workspaces[0].FrameAncestors; len(got) != 1 || got[0] != "http://localhost:8080" {
			t.Fatalf("frame_ancestors = %v, want [http://localhost:8080]", got)
		}
	})

	t.Run("reject invalid entries", func(t *testing.T) {
		cases := []struct {
			name    string
			dev     string
			entries []string
		}{
			{"wildcard", "", []string{"*"}},
			{"wildcard host", "", []string{"https://*.example.com"}},
			{"path", "", []string{"https://parent.example/path"}},
			{"trailing slash", "", []string{"https://parent.example/"}},
			{"query", "", []string{"https://parent.example/?x=1"}},
			{"fragment", "", []string{"https://parent.example/#x"}},
			{"userinfo", "", []string{"https://user@parent.example"}},
			{"csp directive separator", "", []string{"https://parent.example;sandbox"}},
			{"quote", "", []string{"https://parent.example\""}},
			{"comma", "", []string{"https://a.example,b.example"}},
			{"empty port", "", []string{"https://parent.example:"}},
			{"unbracketed ipv6", "", []string{"https://::1"}},
			{"no scheme", "", []string{"parent.example"}},
			{"http in production", "", []string{"http://parent.example"}},
			{"http with dev false", "false", []string{"http://parent.example"}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Setenv("SPACES_DEV", tc.dev)
				t.Setenv("SPACES_WORKSPACES", workspacesWithAncestors(t, tc.entries...))
				_, err := Load()
				if err == nil || !strings.Contains(err.Error(), "SPACES_WORKSPACES: invalid frame_ancestors entry") {
					t.Fatalf("expected invalid frame_ancestors error, got %v", err)
				}
			})
		}
	})

	t.Run("default key absent denies framing", func(t *testing.T) {
		t.Setenv("SPACES_DEV", "")
		t.Setenv("SPACES_WORKSPACES", "")
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		for _, ws := range cfg.Workspaces {
			if len(ws.FrameAncestors) != 0 {
				t.Fatalf("workspace %q unexpectedly allows framing: %v", ws.ID, ws.FrameAncestors)
			}
		}
	})
}
