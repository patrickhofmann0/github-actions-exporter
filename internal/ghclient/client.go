package ghclient

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
	"github.com/google/go-github/v74/github"
	"github.com/prometheus/client_golang/prometheus"
)

type Client struct {
	api *github.Client
}

type transport struct {
	base      http.RoundTripper
	requests  *prometheus.CounterVec
	remaining prometheus.Gauge
}

func New(appID, installationID int64, key, apiURL string, requests *prometheus.CounterVec, remaining prometheus.Gauge) (*Client, error) {
	auth, err := ghinstallation.New(http.DefaultTransport, appID, installationID, []byte(key))
	if err != nil {
		return nil, fmt.Errorf("invalid GitHub App private key: %w", err)
	}
	auth.BaseURL = strings.TrimRight(apiURL, "/")
	httpClient := &http.Client{Transport: &transport{base: auth, requests: requests, remaining: remaining}, Timeout: 60 * time.Second}
	api := github.NewClient(httpClient)
	if apiURL != "https://api.github.com" {
		api.BaseURL, err = url.Parse(strings.TrimRight(apiURL, "/") + "/")
		if err != nil {
			return nil, fmt.Errorf("invalid API URL: %w", err)
		}
	}
	return &Client{api: api}, nil
}

// RoundTrip retries transient failures and rate limits without logging credentials.
func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	endpoint := endpointName(req.URL.Path)
	for attempt := 0; ; attempt++ {
		resp, err := t.base.RoundTrip(req)
		if err != nil {
			t.requests.WithLabelValues(endpoint, "transport_error").Inc()
			return nil, err
		}
		t.requests.WithLabelValues(endpoint, strconv.Itoa(resp.StatusCode)).Inc()
		if n, err := strconv.ParseFloat(resp.Header.Get("X-RateLimit-Remaining"), 64); err == nil {
			t.remaining.Set(n)
		}
		rateLimited := resp.StatusCode == http.StatusTooManyRequests || (resp.StatusCode == http.StatusForbidden && (resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != ""))
		if attempt >= 3 || (!rateLimited && resp.StatusCode < 500) {
			return resp, nil
		}
		delay := time.Duration(1<<attempt) * time.Second
		if n, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && n > 0 {
			delay = time.Duration(n) * time.Second
		} else if reset, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); rateLimited && err == nil {
			if d := time.Until(time.Unix(reset, 0)) + time.Second; d > delay {
				delay = d
			}
		}
		if err := resp.Body.Close(); err != nil {
			return nil, fmt.Errorf("close response before retry: %w", err)
		}
		timer := time.NewTimer(delay)
		select {
		case <-req.Context().Done():
			timer.Stop()
			return nil, req.Context().Err()
		case <-timer.C:
		}
	}
}

func endpointName(path string) string {
	switch {
	case strings.HasSuffix(path, "/installation/repositories"):
		return "repositories"
	case strings.HasSuffix(path, "/jobs"):
		return "jobs"
	case strings.Contains(path, "/attempts/"):
		return "attempt"
	case strings.HasSuffix(path, "/actions/runs"):
		return "runs"
	default:
		return "other"
	}
}

func (c *Client) Repositories(ctx context.Context) ([]*github.Repository, error) {
	var out []*github.Repository
	opts := &github.ListOptions{PerPage: 100}
	for {
		result, resp, err := c.api.Apps.ListRepos(ctx, opts)
		if err != nil {
			return nil, fmt.Errorf("list installation repositories: %w", err)
		}
		out = append(out, result.Repositories...)
		if resp.NextPage == 0 {
			return out, nil
		}
		opts.Page = resp.NextPage
	}
}

func (c *Client) Runs(ctx context.Context, owner, repo string, since time.Time) ([]*github.WorkflowRun, error) {
	var out []*github.WorkflowRun
	opts := &github.ListWorkflowRunsOptions{ListOptions: github.ListOptions{PerPage: 100}}
	for {
		result, resp, err := c.api.Actions.ListRepositoryWorkflowRuns(ctx, owner, repo, opts)
		if err != nil {
			return nil, fmt.Errorf("list runs for %s/%s: %w", owner, repo, err)
		}
		for _, run := range result.WorkflowRuns {
			if !run.GetCreatedAt().Before(since) {
				out = append(out, run)
			}
		}
		if resp.NextPage == 0 || (len(result.WorkflowRuns) > 0 && result.WorkflowRuns[len(result.WorkflowRuns)-1].GetCreatedAt().Before(since)) {
			return out, nil
		}
		opts.Page = resp.NextPage
	}
}

func (c *Client) Attempt(ctx context.Context, owner, repo string, id int64, attempt int) (*github.WorkflowRun, error) {
	run, _, err := c.api.Actions.GetWorkflowRunAttempt(ctx, owner, repo, id, attempt, nil)
	if err != nil {
		return nil, fmt.Errorf("get run attempt %s/%s/%d/%d: %w", owner, repo, id, attempt, err)
	}
	return run, nil
}

func (c *Client) Jobs(ctx context.Context, owner, repo string, id int64, attempt int) ([]*github.WorkflowJob, error) {
	var out []*github.WorkflowJob
	opts := &github.ListOptions{PerPage: 100}
	for {
		result, resp, err := c.api.Actions.ListWorkflowJobsAttempt(ctx, owner, repo, id, int64(attempt), opts)
		if err != nil {
			return nil, fmt.Errorf("list jobs for %s/%s/%d/%d: %w", owner, repo, id, attempt, err)
		}
		out = append(out, result.Jobs...)
		if resp.NextPage == 0 {
			return out, nil
		}
		opts.Page = resp.NextPage
	}
}
