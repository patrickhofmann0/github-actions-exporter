package config

import (
	"strings"
	"testing"
)

func TestLoad(t *testing.T) {
	t.Setenv("GITHUB_APP_ID", "12")
	t.Setenv("GITHUB_APP_INSTALLATION_ID", "34")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", "line1\nline2")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.PrivateKey != "line1\nline2" || c.Branches != "default" {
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
