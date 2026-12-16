package poller

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/go-github/v74/github"
	"github.com/patrickhofmann0/github-actions-exporter/internal/metrics"
)

type Client interface {
	Repositories(context.Context) ([]*github.Repository, error)
	Runs(context.Context, string, string, time.Time) ([]*github.WorkflowRun, error)
	Attempt(context.Context, string, string, int64, int) (*github.WorkflowRun, error)
	Jobs(context.Context, string, string, int64, int) ([]*github.WorkflowJob, error)
}
type attemptKey struct {
	repo    string
	id      int64
	attempt int
}
type attemptData struct {
	run  *github.WorkflowRun
	jobs []*github.WorkflowJob
}
type repoResult struct {
	snapshot metrics.Snapshot
	cache    map[attemptKey]attemptData
	runs     []metrics.WorkflowResult
	jobs     []metrics.JobResult
	err      error
}
type Poller struct {
	client   Client
	metrics  *metrics.Metrics
	lookback time.Duration
	branches string
	cache    map[attemptKey]attemptData
	seeded   bool
	ready    atomic.Bool
}

func New(client Client, m *metrics.Metrics, lookback time.Duration, branches string) *Poller {
	return &Poller{client: client, metrics: m, lookback: lookback, branches: branches, cache: make(map[attemptKey]attemptData)}
}
func (p *Poller) Ready() bool { return p.ready.Load() }

func (p *Poller) Run(ctx context.Context, interval time.Duration, logger *slog.Logger) {
	for {
		if err := p.Poll(ctx); err != nil && ctx.Err() == nil {
			logger.Error("poll failed", "error", err)
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (p *Poller) Poll(ctx context.Context) (err error) {
	started := time.Now()
	defer func() {
		p.metrics.PollDuration.Observe(time.Since(started).Seconds())
		if err != nil {
			p.metrics.Errors.WithLabelValues("poll").Inc()
		}
	}()
	repos, err := p.client.Repositories(ctx)
	if err != nil {
		return err
	}
	s := emptySnapshot()
	s.Repositories = len(repos)
	next := make(map[attemptKey]attemptData)
	var newRuns []metrics.WorkflowResult
	var newJobs []metrics.JobResult
	work := make(chan *github.Repository)
	results := make(chan repoResult)
	var workers sync.WaitGroup
	for i := 0; i < 4; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for repo := range work {
				results <- p.pollRepo(ctx, repo, started)
			}
		}()
	}
	go func() {
		for _, repo := range repos {
			work <- repo
		}
		close(work)
		workers.Wait()
		close(results)
	}()
	for result := range results {
		if result.err != nil {
			if err == nil {
				err = result.err
			}
			continue
		}
		for k, v := range result.snapshot.Workflows {
			s.Workflows[k] = v
		}
		for k, v := range result.snapshot.Jobs {
			s.Jobs[k] = v
		}
		for k, v := range result.snapshot.InProgress {
			s.InProgress[k] = v
		}
		for k, v := range result.snapshot.JobsInProgress {
			s.JobsInProgress[k] = v
		}
		for k, v := range result.cache {
			next[k] = v
		}
		newRuns = append(newRuns, result.runs...)
		newJobs = append(newJobs, result.jobs...)
	}
	if err != nil {
		return err
	}
	p.metrics.Publish(s, newRuns, newJobs, !p.seeded)
	p.cache = next
	p.seeded = true
	p.metrics.LastSuccess.Set(float64(time.Now().Unix()))
	p.ready.Store(true)
	return nil
}

func emptySnapshot() metrics.Snapshot {
	return metrics.Snapshot{Workflows: map[metrics.WorkflowKey]metrics.WorkflowResult{}, Jobs: map[metrics.JobKey]metrics.JobResult{}, InProgress: map[metrics.WorkflowKey]int{}, JobsInProgress: map[metrics.JobKey]int{}}
}

func (p *Poller) pollRepo(ctx context.Context, repo *github.Repository, started time.Time) (result repoResult) {
	s := emptySnapshot()
	next := make(map[attemptKey]attemptData)
	var newRuns []metrics.WorkflowResult
	var newJobs []metrics.JobResult
	process := func() error {
		owner, name := repo.GetOwner().GetLogin(), repo.GetName()
		if owner == "" || name == "" {
			return fmt.Errorf("repository has no owner or name")
		}
		full := owner + "/" + name
		runs, e := p.client.Runs(ctx, owner, name, started.Add(-p.lookback))
		if e != nil {
			return e
		}
		for _, latest := range runs {
			branch := latest.GetHeadBranch()
			if !p.includes(branch, repo.GetDefaultBranch()) {
				continue
			}
			wk := workflowKey(full, latest)
			if _, ok := s.InProgress[wk]; !ok {
				s.InProgress[wk] = 0
			}
			attempts := latest.GetRunAttempt()
			if latest.GetID() == 0 || attempts < 1 {
				return fmt.Errorf("run in %s has invalid ID or attempt", full)
			}
			for attempt := 1; attempt <= attempts; attempt++ {
				key := attemptKey{full, latest.GetID(), attempt}
				data, cached := p.cache[key]
				if !cached {
					run := latest
					if attempt != attempts {
						run, e = p.client.Attempt(ctx, owner, name, latest.GetID(), attempt)
						if e != nil {
							return e
						}
					}
					if run.GetStatus() != "completed" {
						wk := workflowKey(full, run)
						s.InProgress[wk]++
						jobs, e := p.client.Jobs(ctx, owner, name, latest.GetID(), attempt)
						if e != nil {
							return e
						}
						for _, job := range jobs {
							jk := jobKey(full, run, job)
							if _, ok := s.JobsInProgress[jk]; !ok {
								s.JobsInProgress[jk] = 0
							}
							if job.GetStatus() != "completed" {
								s.JobsInProgress[jk]++
							}
						}
						continue
					}
					jobs, e := p.client.Jobs(ctx, owner, name, latest.GetID(), attempt)
					if e != nil {
						return e
					}
					data = attemptData{run: run, jobs: jobs}
				}
				next[key] = data
				result, e := workflowResult(full, data.run)
				if e != nil {
					return e
				}
				if previous, ok := s.Workflows[result.Key]; !ok || result.Timestamp.After(previous.Timestamp) {
					s.Workflows[result.Key] = result
				}
				if !cached {
					newRuns = append(newRuns, result)
				}
				for _, job := range data.jobs {
					if job.GetStatus() != "completed" {
						return fmt.Errorf("job %s/%d is not yet completed", full, job.GetID())
					}
					jr, e := jobResult(full, data.run, job)
					if e != nil {
						return e
					}
					if previous, ok := s.Jobs[jr.Key]; !ok || jr.Timestamp.After(previous.Timestamp) {
						s.Jobs[jr.Key] = jr
					}
					if _, ok := s.JobsInProgress[jr.Key]; !ok {
						s.JobsInProgress[jr.Key] = 0
					}
					if !cached {
						newJobs = append(newJobs, jr)
					}
				}
			}
		}
		return nil
	}
	result.err = process()
	result.snapshot, result.cache, result.runs, result.jobs = s, next, newRuns, newJobs
	return result
}

func (p *Poller) includes(branch, defaultBranch string) bool {
	if p.branches == "*" {
		return true
	}
	for _, b := range strings.Split(p.branches, ",") {
		b = strings.TrimSpace(b)
		if (b == "default" && defaultBranch != "" && branch == defaultBranch) || (b != "default" && b == branch) {
			return true
		}
	}
	return false
}
func workflowKey(repo string, run *github.WorkflowRun) metrics.WorkflowKey {
	name := run.GetName()
	if name == "" {
		name = run.GetPath()
	}
	return metrics.WorkflowKey{Repo: repo, Workflow: name, Branch: run.GetHeadBranch()}
}
func workflowResult(repo string, run *github.WorkflowRun) (metrics.WorkflowResult, error) {
	end, start := run.GetUpdatedAt().Time, run.GetRunStartedAt().Time
	if end.IsZero() || run.GetConclusion() == "" {
		return metrics.WorkflowResult{}, fmt.Errorf("completed run %s/%d has no update time or conclusion", repo, run.GetID())
	}
	result := metrics.WorkflowResult{Key: workflowKey(repo, run), Conclusion: run.GetConclusion(), Timestamp: end}
	if !start.IsZero() && !end.Before(start) {
		result.Duration, result.HasDuration = end.Sub(start).Seconds(), true
	}
	return result, nil
}
func jobKey(repo string, run *github.WorkflowRun, job *github.WorkflowJob) metrics.JobKey {
	return metrics.JobKey{Repo: repo, Workflow: workflowKey(repo, run).Workflow, Job: job.GetName(), Branch: run.GetHeadBranch()}
}
func jobResult(repo string, run *github.WorkflowRun, job *github.WorkflowJob) (metrics.JobResult, error) {
	end, start := job.GetCompletedAt().Time, job.GetStartedAt().Time
	if job.GetConclusion() == "" {
		return metrics.JobResult{}, fmt.Errorf("completed job %s/%d has no conclusion", repo, job.GetID())
	}
	result := metrics.JobResult{Key: jobKey(repo, run, job), Conclusion: job.GetConclusion(), Timestamp: end}
	if end.IsZero() {
		result.Timestamp = run.GetUpdatedAt().Time
	}
	if !end.IsZero() && !start.IsZero() && !end.Before(start) {
		result.Duration, result.HasDuration = end.Sub(start).Seconds(), true
	}
	return result, nil
}
