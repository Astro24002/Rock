package httpapi_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/httpapi"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/testkit"
)

type overviewDirectory struct {
	httpapi.AccountQueries
	calls int
	err   error
}

func (d *overviewDirectory) PlatformOverview(context.Context, time.Time) (persistence.PlatformOverview, error) {
	d.calls++
	return persistence.PlatformOverview{Users: 5, Teams: 4, Projects: 3, Applications: 2, Environments: 1}, d.err
}

func TestAdminOverviewRequiresEffectivePlatformRole(t *testing.T) {
	directory := &overviewDirectory{}
	var reader *fakeReader
	router := newTestRouter(t, fixture{configure: func(r *fakeReader, d *httpapi.Dependencies) {
		reader = r
		r.membership.Membership.Role = team.RoleAdmin
		d.PlatformRoles = r
		d.Clock = testkit.FixedClock{Time: httpNow}
		d.AccountDirectory = directory
	}})
	const path = "/v1/admin/overview"
	denied := performRequest(router, http.MethodGet, path, "Bearer valid-token", map[string][]string{
		"X-Active-Team-Id": {httpTeamID.String()},
	})
	require.Equal(t, http.StatusForbidden, denied.Code)
	requireJSONError(t, denied, "PLATFORM_ROLE_REQUIRED")

	expires := httpNow
	reader.platformRole = team.PlatformRoleBinding{
		ID: uuid.New(), UserID: httpUserID, Role: team.PlatformRoleAdmin, Scope: team.PlatformScopePlatform,
		Status: team.BindingStatusActive, EffectiveAt: httpNow.Add(-time.Hour), ExpiresAt: &expires,
	}
	get := func() *httptest.ResponseRecorder {
		return performRequest(router, http.MethodGet, path, "Bearer valid-token", nil)
	}
	require.Equal(t, http.StatusForbidden, get().Code)
	require.Zero(t, directory.calls)

	reader.platformRole.ExpiresAt = nil
	reader.membershipErr = team.ErrAccessDenied
	ok := get()
	require.Equal(t, http.StatusOK, ok.Code)
	require.Equal(t, map[string]any{
		"users": 5.0, "teams": 4.0, "projects": 3.0, "applications": 2.0, "environments": 1.0,
		"builds_succeeded_24h": 0.0, "builds_failed_24h": 0.0, "deployments_succeeded_24h": 0.0, "deployments_failed_24h": 0.0,
	}, decodeBody(t, ok)["data"])

	directory.err = errors.New("private database details")
	failure := get()
	require.Equal(t, http.StatusInternalServerError, failure.Code)
	requireJSONError(t, failure, "INTERNAL_ERROR")
	require.NotContains(t, failure.Body.String(), "private")
	require.NotContains(t, decodeBody(t, failure), "data")
}
