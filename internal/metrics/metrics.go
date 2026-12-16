package metrics

import (
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

type WorkflowKey struct{ Repo, Workflow, Branch string }
type JobKey struct{ Repo, Workflow, Job, Branch string }
type WorkflowResult struct {
	Key         WorkflowKey
	Conclusion  string
	Duration    float64
	HasDuration bool
	Timestamp   time.Time
}
type JobResult struct {
	Key         JobKey
	Conclusion  string
	Duration    float64
	HasDuration bool
	Timestamp   time.Time
}
type Snapshot struct {
	Workflows      map[WorkflowKey]WorkflowResult
	Jobs           map[JobKey]JobResult
	InProgress     map[WorkflowKey]int
	JobsInProgress map[JobKey]int
	Repositories   int
}
type workflowCounter struct {
	Key        WorkflowKey
	Conclusion string
}
type jobCounter struct {
	Key        JobKey
	Conclusion string
}

type Metrics struct {
	mu           sync.RWMutex
	snapshot     Snapshot
	workflows    map[workflowCounter]uint64
	jobs         map[jobCounter]uint64
	descs        map[string]*prometheus.Desc
	LastSuccess  prometheus.Gauge
	PollDuration prometheus.Histogram
	Errors       *prometheus.CounterVec
	Requests     *prometheus.CounterVec
	RateLimit    prometheus.Gauge
}

func New(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		workflows: make(map[workflowCounter]uint64), jobs: make(map[jobCounter]uint64),
		descs:        map[string]*prometheus.Desc{},
		LastSuccess:  prometheus.NewGauge(prometheus.GaugeOpts{Name: "github_exporter_last_successful_poll_timestamp_seconds", Help: "Unix time of the last fully successful poll."}),
		PollDuration: prometheus.NewHistogram(prometheus.HistogramOpts{Name: "github_exporter_poll_duration_seconds", Help: "Duration of poll cycles."}),
		Errors:       prometheus.NewCounterVec(prometheus.CounterOpts{Name: "github_exporter_poll_errors_total", Help: "Failed poll cycles."}, []string{"stage"}),
		Requests:     prometheus.NewCounterVec(prometheus.CounterOpts{Name: "github_exporter_api_requests_total", Help: "GitHub API responses by endpoint and HTTP status code."}, []string{"endpoint", "code"}),
		RateLimit:    prometheus.NewGauge(prometheus.GaugeOpts{Name: "github_exporter_rate_limit_remaining", Help: "Last observed GitHub API rate limit remaining."}),
	}
	m.descs["workflow_conclusion"] = prometheus.NewDesc("github_workflow_run_last_conclusion", "Conclusion of the latest completed attempt.", []string{"repo", "workflow", "branch", "conclusion"}, nil)
	m.descs["workflow_duration"] = prometheus.NewDesc("github_workflow_run_last_duration_seconds", "Approximate duration of the latest completed attempt.", []string{"repo", "workflow", "branch"}, nil)
	m.descs["workflow_timestamp"] = prometheus.NewDesc("github_workflow_run_last_timestamp_seconds", "Last update of the latest completed attempt, in Unix seconds.", []string{"repo", "workflow", "branch"}, nil)
	m.descs["workflow_count"] = prometheus.NewDesc("github_workflow_runs_completed_total", "Completed workflow attempts observed after initial seeding.", []string{"repo", "workflow", "branch", "conclusion"}, nil)
	m.descs["workflow_running"] = prometheus.NewDesc("github_workflow_runs_in_progress", "Non-completed workflow attempts in the lookback window.", []string{"repo", "workflow", "branch"}, nil)
	m.descs["job_conclusion"] = prometheus.NewDesc("github_workflow_job_last_conclusion", "Conclusion of the latest completed job.", []string{"repo", "workflow", "job", "branch", "conclusion"}, nil)
	m.descs["job_duration"] = prometheus.NewDesc("github_workflow_job_last_duration_seconds", "Duration of the latest completed job.", []string{"repo", "workflow", "job", "branch"}, nil)
	m.descs["job_running"] = prometheus.NewDesc("github_workflow_jobs_in_progress", "Non-completed jobs in workflow attempts within the lookback window.", []string{"repo", "workflow", "job", "branch"}, nil)
	m.descs["job_count"] = prometheus.NewDesc("github_workflow_jobs_completed_total", "Completed jobs observed after initial seeding.", []string{"repo", "workflow", "job", "branch", "conclusion"}, nil)
	m.descs["repos"] = prometheus.NewDesc("github_exporter_repositories", "Repositories accessible to the installation.", nil, nil)
	reg.MustRegister(m, m.LastSuccess, m.PollDuration, m.Errors, m.Requests, m.RateLimit)
	m.Errors.WithLabelValues("poll")
	return m
}

func (m *Metrics) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range m.descs {
		ch <- d
	}
}

func (m *Metrics) Collect(ch chan<- prometheus.Metric) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for k, v := range m.snapshot.Workflows {
		ch <- prometheus.MustNewConstMetric(m.descs["workflow_conclusion"], prometheus.GaugeValue, 1, k.Repo, k.Workflow, k.Branch, v.Conclusion)
		if v.HasDuration {
			ch <- prometheus.MustNewConstMetric(m.descs["workflow_duration"], prometheus.GaugeValue, v.Duration, k.Repo, k.Workflow, k.Branch)
		}
		ch <- prometheus.MustNewConstMetric(m.descs["workflow_timestamp"], prometheus.GaugeValue, float64(v.Timestamp.Unix()), k.Repo, k.Workflow, k.Branch)
	}
	for k, count := range m.snapshot.InProgress {
		ch <- prometheus.MustNewConstMetric(m.descs["workflow_running"], prometheus.GaugeValue, float64(count), k.Repo, k.Workflow, k.Branch)
	}
	for k, v := range m.snapshot.Jobs {
		ch <- prometheus.MustNewConstMetric(m.descs["job_conclusion"], prometheus.GaugeValue, 1, k.Repo, k.Workflow, k.Job, k.Branch, v.Conclusion)
		if v.HasDuration {
			ch <- prometheus.MustNewConstMetric(m.descs["job_duration"], prometheus.GaugeValue, v.Duration, k.Repo, k.Workflow, k.Job, k.Branch)
		}
	}
	for k, count := range m.snapshot.JobsInProgress {
		ch <- prometheus.MustNewConstMetric(m.descs["job_running"], prometheus.GaugeValue, float64(count), k.Repo, k.Workflow, k.Job, k.Branch)
	}
	for k, v := range m.workflows {
		ch <- prometheus.MustNewConstMetric(m.descs["workflow_count"], prometheus.CounterValue, float64(v), k.Key.Repo, k.Key.Workflow, k.Key.Branch, k.Conclusion)
	}
	for k, v := range m.jobs {
		ch <- prometheus.MustNewConstMetric(m.descs["job_count"], prometheus.CounterValue, float64(v), k.Key.Repo, k.Key.Workflow, k.Key.Job, k.Key.Branch, k.Conclusion)
	}
	ch <- prometheus.MustNewConstMetric(m.descs["repos"], prometheus.GaugeValue, float64(m.snapshot.Repositories))
}

func (m *Metrics) Publish(s Snapshot, workflows []WorkflowResult, jobs []JobResult, seed bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.snapshot = s
	// Initialize known series at zero so the first post-seed event is observable.
	for _, v := range workflows {
		for _, conclusion := range []string{"success", "failure", "cancelled", "skipped", "timed_out", "action_required", "neutral", "stale", "startup_failure"} {
			k := workflowCounter{v.Key, conclusion}
			if _, ok := m.workflows[k]; !ok {
				m.workflows[k] = 0
			}
		}
		k := workflowCounter{v.Key, v.Conclusion}
		if !seed {
			m.workflows[k]++
		} else if _, ok := m.workflows[k]; !ok {
			m.workflows[k] = 0
		}
	}
	for _, v := range jobs {
		for _, conclusion := range []string{"success", "failure", "cancelled", "skipped", "timed_out", "action_required", "neutral", "stale", "startup_failure"} {
			k := jobCounter{v.Key, conclusion}
			if _, ok := m.jobs[k]; !ok {
				m.jobs[k] = 0
			}
		}
		k := jobCounter{v.Key, v.Conclusion}
		if !seed {
			m.jobs[k]++
		} else if _, ok := m.jobs[k]; !ok {
			m.jobs[k] = 0
		}
	}
}
