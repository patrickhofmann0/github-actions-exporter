package poller

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-github/v74/github"
	"github.com/patrickhofmann0/github-actions-exporter/internal/metrics"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

type fakeClient struct {
	runs          []*github.WorkflowRun
	previous      map[int]*github.WorkflowRun
	jobs          map[int64][]*github.WorkflowJob
	fail          bool
	jobCalls      int
	defaultBranch string
}

func (f *fakeClient) Repositories(context.Context) ([]*github.Repository, error) {
	defaultBranch := f.defaultBranch
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	return []*github.Repository{{Name: github.Ptr("repo"), Owner: &github.User{Login: github.Ptr("org")}, DefaultBranch: github.Ptr(defaultBranch)}}, nil
}
func (f *fakeClient) Runs(context.Context, string, string, time.Time) ([]*github.WorkflowRun, error) {
	return f.runs, nil
}
func (f *fakeClient) Attempt(_ context.Context, _, _ string, _ int64, n int) (*github.WorkflowRun, error) {
	return f.previous[n], nil
}
func (f *fakeClient) Jobs(_ context.Context, _, _ string, id int64, _ int) ([]*github.WorkflowJob, error) {
	f.jobCalls++
	if f.fail {
		return nil, errors.New("unavailable")
	}
	return f.jobs[id], nil
}
func run(id int64, attempt int, status, conclusion, branch string, at time.Time) *github.WorkflowRun {
	return &github.WorkflowRun{ID: github.Ptr(id), RunAttempt: github.Ptr(attempt), Name: github.Ptr("CI"), HeadBranch: github.Ptr(branch), Status: github.Ptr(status), Conclusion: github.Ptr(conclusion), RunStartedAt: &github.Timestamp{Time: at}, UpdatedAt: &github.Timestamp{Time: at.Add(time.Minute)}}
}
func job(id int64, conclusion string, at time.Time) *github.WorkflowJob {
	return &github.WorkflowJob{ID: github.Ptr(id), Name: github.Ptr("test"), Status: github.Ptr("completed"), Conclusion: github.Ptr(conclusion), StartedAt: &github.Timestamp{Time: at}, CompletedAt: &github.Timestamp{Time: at.Add(30 * time.Second)}}
}
func metric(t *testing.T, reg *prometheus.Registry, name string, labels map[string]string) *dto.Metric {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		if f.GetName() != name {
			continue
		}
		for _, m := range f.Metric {
			found := true
			for k, v := range labels {
				match := false
				for _, l := range m.Label {
					if l.GetName() == k && l.GetValue() == v {
						match = true
						break
					}
				}
				if !match {
					found = false
					break
				}
			}
			if found {
				return m
			}
		}
	}
	return nil
}
func TestSeedCompletionDedupRerunAndFailure(t *testing.T) {
	now := time.Now()
	f := &fakeClient{jobs: map[int64][]*github.WorkflowJob{1: {job(1, "success", now)}, 2: {job(2, "failure", now.Add(time.Minute))}}}
	f.runs = []*github.WorkflowRun{run(1, 1, "completed", "success", "main", now), run(2, 1, "in_progress", "", "main", now), run(3, 1, "completed", "failure", "feature", now)}
	reg := prometheus.NewRegistry()
	m := metrics.New(reg)
	p := New(f, m, 24*time.Hour, "default")
	if err := p.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	counter := func(c string) float64 {
		v := metric(t, reg, "github_workflow_runs_completed_total", map[string]string{"conclusion": c})
		if v == nil {
			t.Fatalf("missing counter %s", c)
		}
		return v.GetCounter().GetValue()
	}
	if counter("success") != 0 || counter("failure") != 0 || !p.Ready() {
		t.Fatal("initial poll must seed without incrementing")
	}
	if n := metric(t, reg, "github_workflow_runs_in_progress", nil).GetGauge().GetValue(); n != 1 {
		t.Fatalf("in progress = %v", n)
	}
	f.runs[1] = run(2, 1, "completed", "failure", "main", now.Add(time.Minute))
	f.fail = true
	if err := p.Poll(context.Background()); err == nil {
		t.Fatal("expected job failure")
	}
	if counter("failure") != 0 {
		t.Fatal("partial failure must not update counters")
	}
	f.fail = false
	if err := p.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if counter("failure") != 1 {
		t.Fatal("completion not counted")
	}
	latest := metric(t, reg, "github_workflow_run_last_conclusion", map[string]string{"conclusion": "failure"})
	if latest == nil {
		t.Fatal("latest failure not published")
	}
	if err := p.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if counter("failure") != 1 {
		t.Fatal("duplicate completion counted")
	}
	f.previous = map[int]*github.WorkflowRun{1: run(1, 1, "completed", "success", "main", now)}
	f.runs[0] = run(1, 2, "completed", "success", "main", now.Add(2*time.Minute))
	if err := p.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if counter("success") != 1 {
		t.Fatal("rerun not counted")
	}
	if metric(t, reg, "github_workflow_run_last_conclusion", map[string]string{"conclusion": "success"}) == nil {
		t.Fatal("rerun not latest")
	}
	if metric(t, reg, "github_workflow_run_last_conclusion", map[string]string{"conclusion": "failure"}) != nil {
		t.Fatal("stale latest conclusion")
	}
}

func TestMissingJobTimestampsDoNotFailPoll(t *testing.T) {
	now := time.Now()
	j := job(1, "skipped", now)
	j.StartedAt = nil
	j.CompletedAt = nil
	f := &fakeClient{runs: []*github.WorkflowRun{run(1, 1, "completed", "success", "main", now)}, jobs: map[int64][]*github.WorkflowJob{1: {j}}}
	reg := prometheus.NewRegistry()
	p := New(f, metrics.New(reg), time.Hour, "*")
	if err := p.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if metric(t, reg, "github_workflow_job_last_conclusion", nil) == nil {
		t.Fatal("skipped job missing")
	}
	if metric(t, reg, "github_workflow_job_last_duration_seconds", nil) != nil {
		t.Fatal("unknown duration should not be emitted")
	}
}

func TestMultipleAttemptsBetweenPolls(t *testing.T) {
	now := time.Now()
	f := &fakeClient{jobs: map[int64][]*github.WorkflowJob{1: {job(1, "success", now)}}}
	reg := prometheus.NewRegistry()
	p := New(f, metrics.New(reg), time.Hour, "*")
	if err := p.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.previous = map[int]*github.WorkflowRun{1: run(1, 1, "completed", "failure", "main", now)}
	f.runs = []*github.WorkflowRun{run(1, 2, "completed", "success", "main", now.Add(time.Minute))}
	if err := p.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, conclusion := range []string{"failure", "success"} {
		got := metric(t, reg, "github_workflow_runs_completed_total", map[string]string{"conclusion": conclusion})
		if got == nil || got.GetCounter().GetValue() != 1 {
			t.Fatalf("attempt %s was not counted", conclusion)
		}
	}
}

func TestJobProgressAndCompletion(t *testing.T) {
	now := time.Now()
	active := job(11, "", now)
	active.Name = github.Ptr("E2E suite")
	active.Status = github.Ptr("in_progress")
	queued := job(12, "", now)
	queued.Name = github.Ptr("E2E suite")
	queued.Status = github.Ptr("queued")
	f := &fakeClient{
		runs: []*github.WorkflowRun{run(1, 1, "in_progress", "", "main", now)},
		jobs: map[int64][]*github.WorkflowJob{1: {active, queued}},
	}

	reg := prometheus.NewRegistry()
	p := New(f, metrics.New(reg), time.Hour, "default")
	labels := map[string]string{"repo": "org/repo", "workflow": "CI", "job": "E2E suite", "branch": "main"}
	if err := p.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := metric(t, reg, "github_workflow_jobs_in_progress", labels); got == nil || got.GetGauge().GetValue() != 2 {
		t.Fatalf("expected two active jobs, got %v", got)
	}
	if got := metric(t, reg, "github_workflow_job_last_conclusion", labels); got != nil {
		t.Fatalf("active jobs must not appear as completed: %v", got)
	}

	f.fail = true
	if err := p.Poll(context.Background()); err == nil {
		t.Fatal("expected job API failure")
	}
	if got := metric(t, reg, "github_workflow_jobs_in_progress", labels); got == nil || got.GetGauge().GetValue() != 2 {
		t.Fatal("failed poll must preserve previous job snapshot")
	}
	f.fail = false
	f.runs[0] = run(1, 1, "completed", "success", "main", now)
	completed := job(11, "success", now)
	completed.Name = github.Ptr("E2E suite")
	f.jobs[1] = []*github.WorkflowJob{completed}
	if err := p.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := metric(t, reg, "github_workflow_jobs_in_progress", labels); got == nil || got.GetGauge().GetValue() != 0 {
		t.Fatalf("completed job should no longer be active: %v", got)
	}
	if got := metric(t, reg, "github_workflow_job_last_conclusion", labels); got == nil {
		t.Fatal("expected completed job result")
	}
	if err := p.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	counterLabels := map[string]string{"repo": "org/repo", "workflow": "CI", "job": "E2E suite", "branch": "main", "conclusion": "success"}
	if got := metric(t, reg, "github_workflow_jobs_completed_total", counterLabels); got == nil || got.GetCounter().GetValue() != 1 {
		t.Fatalf("completion should be counted once: %v", got)
	}
}
