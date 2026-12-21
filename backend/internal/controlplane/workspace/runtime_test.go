package workspace

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestHealthExpiresAtBoundaryAndRejectsFutureObservations(t *testing.T) {
	now := time.Now().UTC()
	for _, test := range []struct {
		name   string
		health *Health
		status string
		fresh  bool
	}{
		{"missing", nil, "unknown", false},
		{"healthy", &Health{Status: "healthy", CheckedAt: &now}, "healthy", true},
		{"partial", &Health{Status: "degraded", CheckedAt: &now}, "degraded", true},
		{"unreachable", &Health{Status: "unknown", CheckedAt: &now}, "unknown", false},
		{"expired", &Health{Status: "healthy", CheckedAt: timePointer(now.Add(-HealthFreshness))}, "stale", false},
		{"future", &Health{Status: "healthy", CheckedAt: timePointer(now.Add(time.Second))}, "stale", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			runtime := Runtime{Health: test.health}
			require.Equal(t, test.status, runtime.CurrentHealth(now).Status)
			require.Equal(t, test.fresh, runtime.HealthFresh(now))
		})
	}
}

func timePointer(value time.Time) *time.Time { return &value }
