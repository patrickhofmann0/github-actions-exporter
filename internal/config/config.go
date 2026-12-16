package config

import (
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	AppID, InstallationID  int64
	PrivateKey             string
	APIURL                 string
	PollInterval, Lookback time.Duration
	Branches               string
	ListenAddr             string
	LogLevel               slog.Level
}

func Load() (Config, error) {
	var c Config
	var err error
	if c.AppID, err = positiveInt("GITHUB_APP_ID"); err != nil {
		return c, err
	}
	if c.InstallationID, err = positiveInt("GITHUB_APP_INSTALLATION_ID"); err != nil {
		return c, err
	}
	c.PrivateKey = os.Getenv("GITHUB_APP_PRIVATE_KEY")
	if c.PrivateKey == "" {
		return c, fmt.Errorf("GITHUB_APP_PRIVATE_KEY is required")
	}
	c.APIURL = value("GITHUB_API_URL", "https://api.github.com")
	u, err := url.Parse(c.APIURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return c, fmt.Errorf("GITHUB_API_URL must be an HTTPS URL without credentials, query, or fragment")
	}
	if c.PollInterval, err = duration("POLL_INTERVAL", "5m"); err != nil {
		return c, err
	}
	if c.Lookback, err = duration("LOOKBACK", "24h"); err != nil {
		return c, err
	}
	c.Branches = value("BRANCHES", "default,main")
	branches := strings.Split(c.Branches, ",")
	for i, branch := range branches {
		trimmed := strings.TrimSpace(branch)
		if trimmed == "" || (len(branches) > 1 && trimmed == "*") {
			return c, fmt.Errorf("BRANCHES must be * or a comma-separated list of branch names and/or default")
		}
		branches[i] = trimmed
	}
	c.Branches = strings.Join(branches, ",")
	c.ListenAddr = value("LISTEN_ADDR", ":9101")
	if err := c.LogLevel.UnmarshalText([]byte(value("LOG_LEVEL", "info"))); err != nil {
		return c, fmt.Errorf("invalid LOG_LEVEL: %w", err)
	}
	return c, nil
}

func value(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func positiveInt(key string) (int64, error) {
	v, err := strconv.ParseInt(os.Getenv(key), 10, 64)
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer", key)
	}
	return v, nil
}

func duration(key, fallback string) (time.Duration, error) {
	d, err := time.ParseDuration(value(key, fallback))
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s must be a positive duration", key)
	}
	return d, nil
}
