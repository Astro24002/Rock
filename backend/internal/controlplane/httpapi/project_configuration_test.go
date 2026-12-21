package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/team"
)

func TestProjectDefaultEnvironmentRequiresExplicitVersionOrNull(t *testing.T) {
	service := &projectConfigurationCommands{}
	router := newCommandTestRouter(t, commandFixture{commands: &fakeCommandService{}, projectCommands: service, membershipRole: team.RoleAdmin})
	projectID, versionID := uuid.New(), uuid.New()
	path := "/v1/teams/" + httpTeamID.String() + "/projects/" + projectID.String() + "/default-environment"
	headers := map[string][]string{"Idempotency-Key": {"project-default"}, "X-Active-Team-Id": {httpTeamID.String()}}
	for _, body := range []string{
		`{"expected_version":1}`,
		`{"expected_version":1,"environment_version_id":"bad"}`,
		`{"expected_version":1,"environment_version_id":123}`,
		`{"expected_version":1,"environment_version_id":null,"extra":true}`,
		`{"expected_version":1,"environment_version_id":null} {}`,
	} {
		response := performJSONRequest(router, http.MethodPatch, path, body, "Bearer valid-token", headers)
		require.Equal(t, http.StatusBadRequest, response.Code, body)
		requireJSONError(t, response, "INVALID_COMMAND")
	}
	require.Empty(t, service.calls)
	for _, body := range []string{`{"expected_version":1,"environment_version_id":"` + versionID.String() + `"}`, `{"expected_version":2,"environment_version_id":null}`} {
		response := performJSONRequest(router, http.MethodPatch, path, body, "Bearer valid-token", headers)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	}
	require.Len(t, service.calls, 2)
	require.Equal(t, command.UpdateProjectDefaultEnvironment{TeamID: httpTeamID, ProjectID: projectID, ExpectedVersion: 1, EnvironmentVersionID: &versionID}, service.calls[0])
	require.Nil(t, service.calls[1].EnvironmentVersionID)
	require.Equal(t, 2, service.calls[1].ExpectedVersion)
}

type projectConfigurationCommands struct {
	calls []command.UpdateProjectDefaultEnvironment
}

func (s *projectConfigurationCommands) CreateProject(context.Context, command.Actor, string, command.CreateProject) (operation.Operation, error) {
	panic("unexpected project creation")
}

func (s *projectConfigurationCommands) UpdateProjectDefaultEnvironment(_ context.Context, _ command.Actor, _ string, input command.UpdateProjectDefaultEnvironment) (operation.Operation, error) {
	s.calls = append(s.calls, input)
	return operation.Operation{ID: uuid.New()}, nil
}
