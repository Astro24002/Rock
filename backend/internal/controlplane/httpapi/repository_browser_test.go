package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/repobrowse"
	"rock/internal/controlplane/team"
)

type repositorySourceFake struct {
	err                  error
	calls                int
	actor, team, project uuid.UUID
}

func TestCandidatePermissions(t *testing.T) {
	path := "/v1/teams/" + httpTeamID.String() + "/projects/" + uuid.NewString() + "/repository/build-candidates?branch=dev&commit=bad"
	for _, role := range []team.Role{team.RoleViewer, team.RoleRelease, team.RoleDeveloper, team.RoleAdmin} {
		source := &repositorySourceFake{}
		router := newCommandTestRouter(t, commandFixture{commands: &fakeCommandService{}, membershipRole: role, repositoryBrowser: repobrowse.New(source)})
		res := performJSONRequest(router, http.MethodGet, path, "", "Bearer valid-token", map[string][]string{"X-Active-Team-Id": {httpTeamID.String()}})
		if role.CanDevelop() {
			require.Equal(t, 422, res.Code)
			require.Equal(t, 1, source.calls)
		} else {
			require.Equal(t, 403, res.Code)
			require.Zero(t, source.calls)
		}
	}
}

func (s *repositorySourceFake) Load(_ context.Context, actor, team, project uuid.UUID) (repobrowse.Access, error) {
	s.calls++
	s.actor, s.team, s.project = actor, team, project
	return repobrowse.Access{}, s.err
}
func TestRepositoryReadsRequireAuthenticationScopeAndSanitizeErrors(t *testing.T) {
	source := &repositorySourceFake{err: repobrowse.ErrCredential}
	router := newCommandTestRouter(t, commandFixture{commands: &fakeCommandService{}, repositoryBrowser: repobrowse.New(source)})
	id := uuid.New()
	path := "/v1/teams/" + httpTeamID.String() + "/projects/" + id.String() + "/repository"
	response := performJSONRequest(router, http.MethodGet, path, "", "", nil)
	require.Equal(t, 401, response.Code)
	require.Zero(t, source.calls)
	response = performJSONRequest(router, http.MethodGet, path, "", "Bearer valid-token", map[string][]string{"X-Active-Team-Id": {uuid.NewString()}})
	require.Equal(t, 400, response.Code)
	require.Zero(t, source.calls)
	headers := map[string][]string{"X-Active-Team-Id": {httpTeamID.String()}}
	for _, test := range []struct {
		err    error
		status int
		code   string
	}{
		{repobrowse.ErrCredential, 409, "REPOSITORY_CREDENTIAL_UNAVAILABLE"},
		{repobrowse.ErrDenied, 403, "ACCESS_DENIED"},
		{repobrowse.ErrNotFound, 404, "REPOSITORY_NOT_FOUND"},
		{repobrowse.ErrConnection, 502, "REPOSITORY_CONNECTION_FAILED"},
	} {
		source.err = test.err
		response = performJSONRequest(router, http.MethodGet, path, "", "Bearer valid-token", headers)
		require.Equal(t, test.status, response.Code)
		requireJSONError(t, response, test.code)
		require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	}
	require.Equal(t, httpUserID, source.actor)
	require.Equal(t, httpTeamID, source.team)
	require.Equal(t, id, source.project)
	before := source.calls
	for _, suffix := range []string{"?refresh=invalid", "/tree?snapshot=bad", "/blob?snapshot=" + uuid.NewString() + "&path=../secret"} {
		response = performJSONRequest(router, http.MethodGet, path+suffix, "", "Bearer valid-token", headers)
		require.Equal(t, 400, response.Code)
	}
	require.Equal(t, before, source.calls)
	router = newCommandTestRouter(t, commandFixture{commands: &fakeCommandService{}, membershipErr: team.ErrAccessDenied, repositoryBrowser: repobrowse.New(source)})
	response = performJSONRequest(router, http.MethodGet, path, "", "Bearer valid-token", headers)
	require.Equal(t, 403, response.Code)
	require.Equal(t, before, source.calls)
}
