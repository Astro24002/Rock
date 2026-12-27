package persistence

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/task"
)

var platformTasks = []string{"repository_sync", "history_watch", "history_cleanup", "project_ci", "artifact_check", "oci_copy", "oci_health", "oci_snapshot", "verification", "runtime_observer", "deployment", "environment_lifecycle", "retention_cleanup"}

type PlatformTask struct {
	Name        string     `json:"name"`
	CheckedAt   time.Time  `json:"checked_at"`
	State       string     `json:"state"`
	Reason      string     `json:"reason"`
	Heartbeat   *time.Time `json:"heartbeat"`
	LastSuccess *time.Time `json:"last_success"`
	NextRun     *time.Time `json:"next_run"`
	Failures    *int       `json:"consecutive_failures"`
}

type taskRecorder struct {
	sync.Mutex
	tasks map[string]PlatformTask
}

var processTasks = taskRecorder{tasks: make(map[string]PlatformTask)}

// RunRetentionTask replaces (not supplements) the uninstrumented retention
// loop at startup. The audit package's cleanup operation still owns all writes.
func (r *Repository) RunRetentionTask(ctx context.Context, report task.Report) {
	task.Poll(ctx, time.Hour, 1, func(ctx context.Context) error {
		run, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		err := r.prunePlatformAudit(run, time.Now().UTC())
		if err != nil && ctx.Err() == nil {
			slog.Error("platform audit retention failed")
		}
		return err
	}, report)
}

// Call RecordPlatformTask once per actual controller cycle, including idle
// polls. A zero next time means the scheduler has not supplied a deadline.
func RecordPlatformTask(name string, next time.Time, err error) {
	processTasks.record(name, time.Now().UTC(), next.UTC(), err)
}

func (r *taskRecorder) record(name string, now, next time.Time, err error) {
	if !slices.Contains(platformTasks, name) || errors.Is(err, context.Canceled) {
		return
	}
	r.Lock()
	defer r.Unlock()
	t := r.tasks[name]
	// Controller workers may finish out of order.
	if t.Heartbeat != nil && now.Before(*t.Heartbeat) {
		return
	}
	t.Heartbeat, t.NextRun = &now, nil
	if !next.IsZero() {
		t.NextRun = &next
	}
	failures := 0
	if err == nil || errors.Is(err, projectci.ErrNoWork) {
		t.LastSuccess = &now
	} else {
		if t.Failures != nil {
			failures = *t.Failures
		}
		failures++
	}
	t.Failures = &failures
	r.tasks[name] = t
}

func PlatformTaskStatus(now time.Time, observer, deployment bool) []PlatformTask {
	return processTasks.snapshot(now, observer, deployment)
}

func (r *taskRecorder) snapshot(now time.Time, observer, deployment bool) []PlatformTask {
	r.Lock()
	defer r.Unlock()
	items := make([]PlatformTask, 0, len(platformTasks))
	for _, name := range platformTasks {
		t := r.tasks[name]
		t.Name, t.CheckedAt = name, now
		switch {
		case name == "runtime_observer" && !observer || name == "deployment" && !deployment:
			t = PlatformTask{Name: name, CheckedAt: now, State: "disabled", Reason: "DISABLED"}
		case t.Heartbeat == nil || t.Heartbeat.After(now):
			t.State, t.Reason = "unknown", "NO_HEARTBEAT"
		case t.NextRun != nil && now.After(t.NextRun.Add(time.Minute)):
			t.State, t.Reason = "error", "OVERDUE"
		case *t.Failures >= 3:
			t.State, t.Reason = "error", "REPEATED_FAILURE"
		case *t.Failures > 0:
			t.State, t.Reason = "degraded", "CYCLE_FAILED"
		case t.NextRun == nil:
			t.State, t.Reason = "unknown", "NO_SCHEDULE"
		default:
			t.State, t.Reason = "ok", "OK"
		}
		items = append(items, t)
	}
	return items
}
