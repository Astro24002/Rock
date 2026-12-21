package httpapi_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/operation"
)

func TestCredentialHTTPProtectsCommandBodyAndResponse(t *testing.T) {
	service := &credentialCommandFake{}
	router := newCommandTestRouter(t, commandFixture{commands: &fakeCommandService{}, credentialCommands: service})
	path := "/v1/teams/" + httpTeamID.String() + "/credentials"
	headers := map[string][]string{"Idempotency-Key": {"register-credential"}, "X-Active-Team-Id": {httpTeamID.String()}}
	body := `{"name":"git","kind":"git_https","endpoint":"https://github.com","username":"user","secret":"test-secret-canary"}`
	for _, invalid := range []string{
		strings.TrimSuffix(body, "}") + `,"actor_user_id":"` + uuid.NewString() + `"}`,
		strings.TrimSuffix(body, "}") + `,"team_id":"` + uuid.NewString() + `"}`,
		body + ` {}`,
		strings.Replace(body, "test-secret-canary", strings.Repeat("x", 32768), 1),
	} {
		response := performJSONRequest(router, http.MethodPost, path, invalid, "Bearer valid-token", headers)
		require.Equal(t, 400, response.Code)
		require.NotContains(t, response.Body.String(), "test-secret-canary")
	}
	require.Empty(t, service.calls)
	response := performJSONRequest(router, http.MethodPost, path, body, "Bearer valid-token", headers)
	require.Equal(t, 200, response.Code)
	require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	require.NotContains(t, response.Body.String(), "test-secret-canary")
	require.Len(t, decodeBody(t, response)["data"].(map[string]any), 1)
	require.Len(t, service.calls, 1)
	require.Equal(t, httpTeamID, service.calls[0].TeamID)
	require.Equal(t, "test-secret-canary", service.calls[0].Secret)
	response = performJSONRequest(router, http.MethodPost, path, body, "Bearer valid-token", nil)
	require.Equal(t, 400, response.Code)
	require.Len(t, service.calls, 1)
}

func TestCredentialHTTPMapsUnavailableAndDoesNotAddSecretReadEndpoint(t *testing.T) {
	router := newCommandTestRouter(t, commandFixture{commands: &fakeCommandService{}})
	path := "/v1/teams/" + httpTeamID.String() + "/credentials"
	response := performJSONRequest(router, http.MethodGet, path, "", "Bearer valid-token", map[string][]string{"X-Active-Team-Id": {httpTeamID.String()}})
	require.Equal(t, 503, response.Code)
	requireJSONError(t, response, "CREDENTIALS_UNAVAILABLE")
	response = performJSONRequest(router, http.MethodGet, path+"/"+uuid.NewString(), "", "Bearer valid-token", nil)
	require.Equal(t, http.StatusMethodNotAllowed, response.Code)
}

type credentialCommandFake struct{ calls []command.RegisterCredential }

func (s *credentialCommandFake) RegisterCredential(_ context.Context, _ command.Actor, _ string, input command.RegisterCredential) (operation.Operation, error) {
	s.calls = append(s.calls, input)
	return operation.Operation{ID: uuid.New()}, nil
}
func (*credentialCommandFake) RevokeCredential(context.Context, command.Actor, string, command.RevokeCredential) (operation.Operation, error) {
	panic("unexpected revoke")
}
