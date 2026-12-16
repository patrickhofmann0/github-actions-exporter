package poller

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-github/v74/github"
	"github.com/patrickhofmann0/github-actions-exporter/internal/metrics"
	"github.com/prometheus/client_golang/prometheus"
)

func TestDefaultAndMainBranches(t *testing.T) {
	now := time.Now()
	f := &fakeClient{
		defaultBranch: "develop",
		runs: []*github.WorkflowRun{
			run(1, 1, "completed", "success", "develop", now),
			run(2, 1, "completed", "success", "main", now),
			run(3, 1, "completed", "success", "feature", now),
		},
		jobs: map[int64][]*github.WorkflowJob{
			1: {job(1, "success", now)}, 2: {job(2, "success", now)}, 3: {job(3, "success", now)},
		},
	}
	reg := prometheus.NewRegistry()
	p := New(f, metrics.New(reg), time.Hour, "default,main")
	if err := p.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, branch := range []string{"develop", "main"} {
		for _, name := range []string{"github_workflow_run_last_conclusion", "github_workflow_job_last_conclusion"} {
			if metric(t, reg, name, map[string]string{"branch": branch}) == nil {
				t.Errorf("%s missing for %s", name, branch)
			}
		}
	}
	if metric(t, reg, "github_workflow_run_last_conclusion", map[string]string{"branch": "feature"}) != nil {
		t.Fatal("unexpected feature branch")
	}
	if f.jobCalls != 2 {
		t.Fatalf("expected 2 job requests, got %d", f.jobCalls)
	}
	f.defaultBranch = "main"
	if err := p.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.jobCalls != 2 {
		t.Fatalf("default=main must not request or count main twice; requests: %d", f.jobCalls)
	}
}

func TestBranchSelection(t *testing.T) {
	for _, tc := range []struct {
		selection, branch, defaultBranch string
		want                             bool
	}{
		{"default,main", "develop", "develop", true},
		{"default,main", "main", "develop", true},
		{"default,main", "feature", "develop", false},
		{"default,main", "main", "main", true},
		{"default,main", "main", "", true},
		{"default", "main", "develop", false},
		{"main,release", "release", "develop", true},
		{"*", "feature", "develop", true},
	} {
		p := &Poller{branches: tc.selection}
		if got := p.includes(tc.branch, tc.defaultBranch); got != tc.want {
			t.Errorf("includes(%q, %q, %q) = %v, want %v", tc.selection, tc.branch, tc.defaultBranch, got, tc.want)
		}
	}
}
