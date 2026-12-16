package config

import (
	"strings"
	"testing"
)

func TestLoad(t *testing.T) {
	t.Setenv("GITHUB_APP_ID", "12")
	t.Setenv("GITHUB_APP_INSTALLATION_ID", "34")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", "line1\nline2")
	t.Setenv("BRANCHES", "")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.PrivateKey != "line1\nline2" || c.Branches != "default,main" {
		t.Fatalf("unexpected config: branches=%q", c.Branches)
	}
}

func TestInvalidConfig(t *testing.T) {
	for _, tc := range []struct{ key, value, want string }{
		{"GITHUB_APP_ID", "0", "GITHUB_APP_ID"},
		{"GITHUB_APP_INSTALLATION_ID", "bad", "GITHUB_APP_INSTALLATION_ID"},
		{"GITHUB_APP_PRIVATE_KEY", "", "GITHUB_APP_PRIVATE_KEY"},
		{"POLL_INTERVAL", "0s", "POLL_INTERVAL"},
		{"LOOKBACK", "-1s", "LOOKBACK"},
		{"BRANCHES", "main,,develop", "BRANCHES"},
		{"BRANCHES", "default, *", "BRANCHES"},
		{"GITHUB_API_URL", "http://example.com", "GITHUB_API_URL"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			t.Setenv("GITHUB_APP_ID", "12")
			t.Setenv("GITHUB_APP_INSTALLATION_ID", "34")
			t.Setenv("GITHUB_APP_PRIVATE_KEY", "not logged")
			t.Setenv(tc.key, tc.value)
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %s error, got %v", tc.want, err)
			}

		})
	}
}

func TestBranchConfiguration(t *testing.T) {
	t.Setenv("GITHUB_APP_ID", "12")
	t.Setenv("GITHUB_APP_INSTALLATION_ID", "34")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", "key")
	for _, tc := range []struct{ input, want string }{
		{"default,main,release", "default,main,release"},
		{"default", "default"},
		{" * ", "*"},
		{" default, main ", "default,main"},
	} {
		t.Run(tc.input, func(t *testing.T) {
			t.Setenv("BRANCHES", tc.input)
			c, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if c.Branches != tc.want {
				t.Fatalf("branches = %q, want %q", c.Branches, tc.want)
			}
		})
	}
}
