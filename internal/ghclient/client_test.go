package ghclient

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/go-github/v74/github"
	"github.com/patrickhofmann0/github-actions-exporter/internal/metrics"
	"github.com/patrickhofmann0/github-actions-exporter/internal/poller"
	"github.com/prometheus/client_golang/prometheus"
)

func TestPrivateKey(t *testing.T) {
	reg := prometheus.NewRegistry()
	requests := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_requests_total", Help: "test"}, []string{"endpoint", "code"})
	remaining := prometheus.NewGauge(prometheus.GaugeOpts{Name: "test_remaining", Help: "test"})
	reg.MustRegister(requests, remaining)
	if _, err := New(1, 2, "invalid-secret", "https://api.github.com", requests, remaining); err == nil || strings.Contains(err.Error(), "invalid-secret") {
		t.Fatalf("invalid PEM should fail without exposing input: %v", err)
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	if _, err := New(1, 2, string(pemKey), "https://api.github.com", requests, remaining); err != nil {
		t.Fatal(err)
	}
}

func TestPaginationAndAttempts(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/installation/repositories":
			if r.URL.Query().Get("page") == "" {
				w.Header().Set("Link", fmt.Sprintf(`<%s/installation/repositories?page=2>; rel="next"`, server.URL))
				writeResponse(t, w, `{"repositories":[{"name":"one","owner":{"login":"org"}}]}`)
			} else {
				writeResponse(t, w, `{"repositories":[{"name":"two","owner":{"login":"org"}}]}`)
			}
		case "/repos/org/one/actions/runs":
			writeResponse(t, w, `{"workflow_runs":[{"id":123,"created_at":"2025-01-02T00:00:00Z"},{"id":124,"created_at":"2024-01-02T00:00:00Z"}]}`)
		case "/repos/org/one/actions/runs/123/attempts/1":
			writeResponse(t, w, `{"id":123,"run_attempt":1}`)
		case "/repos/org/one/actions/runs/123/attempts/1/jobs":
			if r.URL.Query().Get("page") == "" {
				w.Header().Set("Link", fmt.Sprintf(`<%s/repos/org/one/actions/runs/123/attempts/1/jobs?page=2>; rel="next"`, server.URL))
				writeResponse(t, w, `{"jobs":[{"id":1}]}`)
			} else {
				writeResponse(t, w, `{"jobs":[{"id":2}]}`)
			}
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer server.Close()
	api := github.NewClient(server.Client())
	api.BaseURL, _ = url.Parse(server.URL + "/")
	c := &Client{api: api}
	repos, err := c.Repositories(context.Background())
	if err != nil || len(repos) != 2 {
		t.Fatalf("repositories: %d %v", len(repos), err)
	}
	runs, err := c.Runs(context.Background(), "org", "one", time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil || len(runs) != 1 || runs[0].GetID() != 123 {
		t.Fatalf("runs: %v %v", runs, err)
	}
	attempt, err := c.Attempt(context.Background(), "org", "one", 123, 1)
	if err != nil || attempt.GetRunAttempt() != 1 {
		t.Fatalf("attempt: %v %v", attempt, err)
	}
	jobs, err := c.Jobs(context.Background(), "org", "one", 123, 1)
	if err != nil || len(jobs) != 2 {
		t.Fatalf("jobs: %v %v", jobs, err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestRetryCancellation(t *testing.T) {
	tr := &transport{base: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": []string{"60"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
	}), requests: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "requests_total", Help: "test"}, []string{"endpoint", "code"}), remaining: prometheus.NewGauge(prometheus.GaugeOpts{Name: "remaining", Help: "test"})}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://example.com", nil)
	if _, err := tr.RoundTrip(req); err != context.Canceled {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestRetryTransientResponse(t *testing.T) {
	calls := 0
	tr := &transport{
		base: roundTripFunc(func(*http.Request) (*http.Response, error) {
			calls++
			code := http.StatusInternalServerError
			if calls == 2 {
				code = http.StatusOK
			}
			return &http.Response{StatusCode: code, Header: http.Header{"X-Ratelimit-Remaining": []string{"42"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
		}),
		requests:  prometheus.NewCounterVec(prometheus.CounterOpts{Name: "requests_total", Help: "test"}, []string{"endpoint", "code"}),
		remaining: prometheus.NewGauge(prometheus.GaugeOpts{Name: "remaining", Help: "test"}),
	}
	req, _ := http.NewRequest("GET", "https://example.com/repos/o/r/actions/runs", nil)
	resp, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			t.Error(err)
		}
	}()
	if calls != 2 || resp.StatusCode != http.StatusOK {
		t.Fatalf("calls=%d, status=%d", calls, resp.StatusCode)
	}
}

func TestAppAuthenticationAndPollIntegration(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		auth := strings.Fields(r.Header.Get("Authorization"))
		if len(auth) != 2 || (auth[0] != "Bearer" && auth[0] != "token") {
			http.Error(w, "missing authentication", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/app/installations/2/access_tokens":
			writeResponse(t, w, fmt.Sprintf(`{"token":"test-installation-token","expires_at":%q}`, now.Add(time.Hour).Format(time.RFC3339)))
		case "/installation/repositories":
			writeResponse(t, w, `{"repositories":[{"name":"repo","owner":{"login":"org"},"default_branch":"main"}]}`)
		case "/repos/org/repo/actions/runs":
			writeResponse(t, w, fmt.Sprintf(`{"workflow_runs":[{"id":123,"run_attempt":1,"name":"CI","head_branch":"main","status":"completed","conclusion":"success","created_at":%q,"run_started_at":%q,"updated_at":%q}]}`, now.Format(time.RFC3339), now.Format(time.RFC3339), now.Add(time.Minute).Format(time.RFC3339)))
		case "/repos/org/repo/actions/runs/123/attempts/1/jobs":
			writeResponse(t, w, fmt.Sprintf(`{"jobs":[{"id":5,"name":"test","status":"completed","conclusion":"success","started_at":%q,"completed_at":%q}]}`, now.Format(time.RFC3339), now.Add(time.Minute).Format(time.RFC3339)))
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer server.Close()
	previous := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	defer func() { http.DefaultTransport = previous }()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	reg := prometheus.NewRegistry()
	m := metrics.New(reg)
	client, err := New(1, 2, string(pemKey), server.URL, m.Requests, m.RateLimit)
	if err != nil {
		t.Fatal(err)
	}
	p := poller.New(client, m, time.Hour, "default")
	if err := p.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var workflow, job bool
	for _, family := range families {
		switch family.GetName() {
		case "github_workflow_run_last_conclusion":
			workflow = len(family.Metric) == 1
		case "github_workflow_job_last_conclusion":
			job = len(family.Metric) == 1
		}
	}
	if !p.Ready() || !workflow || !job {
		t.Fatalf("ready=%v workflow=%v job=%v", p.Ready(), workflow, job)
	}
}

func writeResponse(t *testing.T, w http.ResponseWriter, body string) {
	t.Helper()
	if _, err := io.WriteString(w, body); err != nil {
		t.Errorf("write response: %v", err)
	}
}
