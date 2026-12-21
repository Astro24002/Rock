package httpapi

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/team"
)

type telemetryStub struct {
	calls []persistence.TelemetryRequest
}

func (s *telemetryStub) QueryTelemetry(_ context.Context, in persistence.TelemetryRequest) (persistence.TelemetryWindow, error) {
	s.calls = append(s.calls, in)
	return persistence.TelemetryWindow{}, nil
}

func TestTelemetryBoundary(t *testing.T) {
	s := &telemetryStub{}
	h := handlers{telemetry: s}
	for _, tc := range []struct {
		role   team.Role
		query  string
		status int
	}{
		{team.RoleViewer, "minutes=360&logs=false", 200},
		{team.RoleViewer, "logs=true", 403},
		{team.RoleDeveloper, "logs=true&minutes=60", 200},
		{team.RoleAdmin, "team_id=other", 400},
		{team.RoleAdmin, "minutes=15&minutes=60", 400},
		{team.RoleAdmin, "minutes=361", 400},
		{team.RoleAdmin, "logs=1", 400},
		{team.RoleAdmin, "query=%zz", 400},
	} {
		c, w := deliveryContext(tc.role, "GET", "")
		scope := scopeFrom(c)
		id := uuid.New()
		scope.MembershipID = &id
		c.Set(contextScope, scope)
		c.Request.URL.RawQuery = tc.query
		h.telemetryWindow(c)
		require.Equal(t, tc.status, w.Code, tc.query)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	}
	require.Len(t, s.calls, 2)
	require.Equal(t, 360, s.calls[0].Minutes)
	require.True(t, s.calls[1].Logs)
}
