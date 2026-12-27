package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/repobrowse"
)

func TestPlatformStatusControllerHeartbeats(t *testing.T) {
	t.Setenv("ROCK_RUNTIME_OBSERVER", "true")
	t.Setenv("ROCK_DIRECT_DEPLOYMENTS", "true")
	periods := map[string]time.Duration{
		"oci_copy": 2 * time.Second, "oci_health": time.Minute, "oci_snapshot": 2 * time.Second,
		"repository_sync": time.Minute, "history_watch": 15 * time.Second, "history_cleanup": time.Hour,
		"project_ci": 2 * time.Second, "artifact_check": 3 * time.Second, "verification": 3 * time.Second,
		"runtime_observer": 5 * time.Second, "deployment": 3 * time.Second,
		"environment_lifecycle": 30 * time.Second, "retention_cleanup": time.Hour,
	}
	tasks := persistence.PlatformTaskStatus(time.Now(), true, true)
	require.Len(t, tasks, len(periods))
	for _, task := range tasks {
		require.Contains(t, periods, task.Name)
	}
	for _, scenario := range []string{"idle", "database unavailable"} {
		t.Run(scenario, func(t *testing.T) {
			db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
			require.NoError(t, err)
			pool, err := db.DB()
			require.NoError(t, err)
			pool.SetMaxOpenConns(1)
			t.Cleanup(func() { pool.Close() })
			require.NoError(t, persistence.AutoMigrateForTest(db))
			if scenario != "idle" {
				require.NoError(t, pool.Close())
			}
			repo := persistence.NewRepository(db)
			vault := &credential.Vault{}
			browser := repobrowse.New(persistence.NewRepositoryBrowserSource(repo, vault))
			type completion struct {
				name string
				next time.Time
				err  error
			}
			results := make(chan completion, len(periods))
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			started := time.Now()
			wait := startControllers(ctx, repo, browser, vault, func(name string, next time.Time, err error) {
				select {
				case results <- completion{name, next, err}:
				case <-ctx.Done():
				}
			})
			defer func() { cancel(); wait() }()
			seen := map[string]bool{}
			for len(seen) < len(periods) {
				select {
				case <-ctx.Done():
					t.Fatalf("missing controller reports; received %v", seen)
				case result := <-results:
					require.Contains(t, periods, result.name)
					if seen[result.name] {
						continue
					}
					seen[result.name] = true
					scheduled := result.next.Add(-periods[result.name])
					require.False(t, scheduled.Before(started), result.name)
					require.False(t, scheduled.After(time.Now()), result.name)
					if scenario == "idle" {
						if !errors.Is(result.err, projectci.ErrNoWork) {
							require.NoError(t, result.err, result.name)
						}
					} else {
						require.Error(t, result.err, result.name)
						require.NotErrorIs(t, result.err, projectci.ErrNoWork, result.name)
					}
				}
			}
			if scenario == "idle" {
				var rows int64
				require.NoError(t, db.Table("platform_audit_events").Where("action='retention.cleanup' AND result='succeeded'").Count(&rows).Error)
				require.EqualValues(t, 1, rows, "exactly one startup retention pass")
			}
		})
	}
}
