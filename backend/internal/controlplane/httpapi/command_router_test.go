package httpapi_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/authn"
	"rock/internal/controlplane/authorization"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/httpapi"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/repobrowse"
	"rock/internal/controlplane/scope"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/testkit"
)

func TestCreateTeamCommandRequiresOneCleanIdempotencyKey(t *testing.T) {
	service := &fakeCommandService{operationID: uuid.New()}
	router := newCommandTestRouter(t, commandFixture{commands: service})
	body := `{"slug":"platform-team","name":"Platform Team"}`

	tests := []struct {
		name    string
		headers map[string][]string
	}{
		{name: "missing"},
		{name: "duplicate", headers: map[string][]string{"Idempotency-Key": {"one", "two"}}},
		{name: "empty", headers: map[string][]string{"Idempotency-Key": {""}}},
		{name: "whitespace", headers: map[string][]string{"Idempotency-Key": {" key"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			response := performJSONRequest(router, http.MethodPost, "/v1/teams", body, "Bearer valid-token", tt.headers)
			require.Equal(t, http.StatusBadRequest, response.Code)
			requireJSONError(t, response, "IDEMPOTENCY_KEY_REQUIRED")
		})
	}
	require.Empty(t, service.createCalls)
}

func TestCreateTeamCommandLimitsIdempotencyKeyTo255Bytes(t *testing.T) {
	service := &fakeCommandService{operationID: uuid.New()}
	router := newCommandTestRouter(t, commandFixture{commands: service})
	body := `{"slug":"platform-team","name":"Platform Team"}`

	acceptedKey := strings.Repeat("a", 255)
	accepted := performJSONRequest(router, http.MethodPost, "/v1/teams", body, "Bearer valid-token", map[string][]string{"Idempotency-Key": {acceptedKey}})
	require.Equal(t, http.StatusOK, accepted.Code)
	require.Len(t, service.createCalls, 1)
	require.Equal(t, acceptedKey, service.createCalls[0].key)

	rejected := performJSONRequest(router, http.MethodPost, "/v1/teams", body, "Bearer valid-token", map[string][]string{"Idempotency-Key": {strings.Repeat("a", 256)}})
	require.Equal(t, http.StatusBadRequest, rejected.Code)
	requireJSONError(t, rejected, "IDEMPOTENCY_KEY_REQUIRED")
	require.Len(t, service.createCalls, 1)
}

func TestCreateTeamCommandUsesPlatformScopeAndReturnsOnlyOperationID(t *testing.T) {
	operationID := uuid.New()
	service := &fakeCommandService{operationID: operationID}
	router := newCommandTestRouter(t, commandFixture{commands: service})

	response := performJSONRequest(router, http.MethodPost, "/v1/teams", `{"slug":"platform-team","name":"Platform Team"}`, "Bearer valid-token", map[string][]string{
		"Idempotency-Key": {"create-team-1"}, "X-Request-ID": {"command-request-1"},
	})
	require.Equal(t, http.StatusOK, response.Code)
	body := decodeBody(t, response)
	require.Equal(t, "command-request-1", body["request_id"])
	data := body["data"].(map[string]any)
	require.Equal(t, operationID.String(), data["operation_id"])
	require.Len(t, data, 1)
	require.Len(t, service.createCalls, 1)
	require.Equal(t, "create-team-1", service.createCalls[0].key)
	require.Equal(t, command.CreateTeam{Slug: "platform-team", Name: "Platform Team"}, service.createCalls[0].create)
	require.Equal(t, scope.ScopePlatform, service.createCalls[0].actor.Scope.ScopeType)
	require.Nil(t, service.createCalls[0].actor.Scope.ActiveTeamID)
	require.Nil(t, service.createCalls[0].actor.Scope.MembershipID)
	require.Nil(t, service.createCalls[0].actor.Scope.MembershipRole)
}

func TestCommandRejectsBodyActorAndTeamOverrides(t *testing.T) {
	service := &fakeCommandService{operationID: uuid.New()}
	router := newCommandTestRouter(t, commandFixture{commands: service, membershipRole: team.RoleAdmin})
	path := "/v1/teams/" + httpTeamID.String() + "/memberships"

	response := performJSONRequest(router, http.MethodPost, path, `{"team_id":"`+uuid.NewString()+`","actor_user_id":"`+uuid.NewString()+`","user_id":"`+uuid.NewString()+`","role":"developer"}`, "Bearer valid-token", map[string][]string{
		"Idempotency-Key": {"grant-override"}, "X-Active-Team-Id": {httpTeamID.String()},
	})
	require.Equal(t, http.StatusBadRequest, response.Code)
	requireJSONError(t, response, "INVALID_COMMAND")
	require.Empty(t, service.grantCalls)

	trailing := performJSONRequest(router, http.MethodPost, path, `{"user_id":"`+uuid.NewString()+`","role":"developer"} {"user_id":"`+uuid.NewString()+`"}`, "Bearer valid-token", map[string][]string{
		"Idempotency-Key": {"grant-trailing"}, "X-Active-Team-Id": {httpTeamID.String()},
	})
	require.Equal(t, http.StatusBadRequest, trailing.Code)
	requireJSONError(t, trailing, "INVALID_COMMAND")
	require.Empty(t, service.grantCalls)
}

func TestTeamAdminCommandRequiresMatchingExplicitScope(t *testing.T) {
	service := &fakeCommandService{operationID: uuid.New()}
	router := newCommandTestRouter(t, commandFixture{commands: service, membershipRole: team.RoleAdmin, requireTeamScope: true})
	path := "/v1/teams/" + httpTeamID.String() + "/memberships"
	targetUserID := uuid.New()
	body := `{"user_id":"` + targetUserID.String() + `","role":"developer"}`

	missing := performJSONRequest(router, http.MethodPost, path, body, "Bearer valid-token", map[string][]string{"Idempotency-Key": {"grant-missing-scope"}})
	require.Equal(t, http.StatusForbidden, missing.Code)
	requireJSONError(t, missing, "TEAM_ADMIN_REQUIRED")

	mismatch := performJSONRequest(router, http.MethodPost, path, body, "Bearer valid-token", map[string][]string{
		"Idempotency-Key": {"grant-mismatch-scope"}, "X-Active-Team-Id": {uuid.NewString()},
	})
	require.Equal(t, http.StatusBadRequest, mismatch.Code)
	requireJSONError(t, mismatch, "INVALID_TEAM_CONTEXT")

	ok := performJSONRequest(router, http.MethodPost, path, body, "Bearer valid-token", map[string][]string{
		"Idempotency-Key": {"grant-team-admin"}, "X-Active-Team-Id": {httpTeamID.String()},
	})
	require.Equal(t, http.StatusOK, ok.Code)
	require.Len(t, service.grantCalls, 2)
	require.Equal(t, scope.ScopePlatform, service.grantCalls[0].actor.Scope.ScopeType)
	require.Equal(t, scope.ScopeTeam, service.grantCalls[1].actor.Scope.ScopeType)
	require.Equal(t, httpTeamID, *service.grantCalls[1].actor.Scope.ActiveTeamID)
	require.Equal(t, team.RoleAdmin, *service.grantCalls[1].actor.Scope.MembershipRole)
	require.Equal(t, httpTeamID, service.grantCalls[1].grant.TeamID)
	require.Equal(t, targetUserID, service.grantCalls[1].grant.UserID)
	require.Equal(t, team.RoleDeveloper, service.grantCalls[1].grant.Role)
}

func TestPlatformAdminCommandUsesPlatformScopeWithoutMembership(t *testing.T) {
	service := &fakeCommandService{operationID: uuid.New()}
	router := newCommandTestRouter(t, commandFixture{commands: service, membershipErr: team.ErrAccessDenied})
	path := "/v1/teams/" + httpTeamID.String() + "/memberships"

	response := performJSONRequest(router, http.MethodPost, path, `{"user_id":"`+uuid.NewString()+`","role":"developer"}`, "Bearer valid-token", map[string][]string{
		"Idempotency-Key": {"platform-grant"},
	})
	require.Equal(t, http.StatusOK, response.Code)
	require.Len(t, service.grantCalls, 1)
	require.Equal(t, scope.ScopePlatform, service.grantCalls[0].actor.Scope.ScopeType)
	require.Nil(t, service.grantCalls[0].actor.Scope.ActiveTeamID)
	require.Nil(t, service.grantCalls[0].actor.Scope.MembershipID)
	require.Nil(t, service.grantCalls[0].actor.Scope.MembershipRole)
}

func TestExplicitTeamContextDoesNotEscalatePlatformAdmin(t *testing.T) {
	service := &fakeCommandService{operationID: uuid.New()}
	router := newCommandTestRouter(t, commandFixture{
		commands:       service,
		membershipRole: team.RoleViewer,
		platformRole: team.PlatformRoleBinding{
			ID: uuid.New(), UserID: httpUserID, Role: team.PlatformRoleAdmin, Scope: team.PlatformScopePlatform,
			Status: team.BindingStatusActive, EffectiveAt: httpNow.Add(-time.Hour),
		},
	})
	path := "/v1/teams/" + httpTeamID.String() + "/memberships"

	response := performJSONRequest(router, http.MethodPost, path, `{"user_id":"`+uuid.NewString()+`","role":"developer"}`, "Bearer valid-token", map[string][]string{
		"Idempotency-Key": {"platform-over-viewer"}, "X-Active-Team-Id": {httpTeamID.String()},
	})

	require.Equal(t, http.StatusOK, response.Code)
	require.Len(t, service.grantCalls, 1)
	require.Equal(t, scope.ScopeTeam, service.grantCalls[0].actor.Scope.ScopeType)
	require.Equal(t, team.RoleViewer, *service.grantCalls[0].actor.Scope.MembershipRole)
}

func TestRevokeMembershipCommandForwardsPathUUIDsAndReturnsOperationID(t *testing.T) {
	operationID := uuid.New()
	service := &fakeCommandService{operationID: operationID}
	router := newCommandTestRouter(t, commandFixture{commands: service, membershipRole: team.RoleAdmin})
	path := "/v1/teams/" + httpTeamID.String() + "/memberships/" + httpMemberID.String() + "/revoke"

	response := performJSONRequest(router, http.MethodPost, path, `{"expected_version":7}`, "Bearer valid-token", map[string][]string{
		"Idempotency-Key": {"revoke-success"}, "X-Active-Team-Id": {httpTeamID.String()}, "X-Request-ID": {"revoke-success-request"},
	})
	require.Equal(t, http.StatusOK, response.Code)
	body := decodeBody(t, response)
	require.Equal(t, "revoke-success-request", body["request_id"])
	data := body["data"].(map[string]any)
	require.Equal(t, operationID.String(), data["operation_id"])
	require.Len(t, data, 1)
	require.Len(t, service.revokeCalls, 1)
	require.Equal(t, "revoke-success", service.revokeCalls[0].key)
	require.Equal(t, command.RevokeMembership{TeamID: httpTeamID, MembershipID: httpMemberID, ExpectedVersion: 7}, service.revokeCalls[0].revoke)
}

func TestCommandRejectsUnauthenticatedAndInvalidPathUUIDRequests(t *testing.T) {
	service := &fakeCommandService{operationID: uuid.New()}
	router := newCommandTestRouter(t, commandFixture{commands: service, membershipRole: team.RoleAdmin})

	unauthenticated := performJSONRequest(router, http.MethodPost, "/v1/teams", `{"slug":"platform-team","name":"Platform Team"}`, "", map[string][]string{"Idempotency-Key": {"no-auth"}})
	require.Equal(t, http.StatusUnauthorized, unauthenticated.Code)
	requireJSONError(t, unauthenticated, "AUTHENTICATION_REQUIRED")

	invalidMembershipID := performJSONRequest(router, http.MethodPost, "/v1/teams/"+httpTeamID.String()+"/memberships/not-a-uuid/revoke", `{"expected_version":1}`, "Bearer valid-token", map[string][]string{
		"Idempotency-Key": {"invalid-membership-id"}, "X-Active-Team-Id": {httpTeamID.String()},
	})
	require.Equal(t, http.StatusBadRequest, invalidMembershipID.Code)
	requireJSONError(t, invalidMembershipID, "INVALID_COMMAND")
	require.Empty(t, service.revokeCalls)
}

func TestCommandMapsStableErrors(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{name: "invalid", err: command.ErrInvalidCommand, status: http.StatusBadRequest, code: "INVALID_COMMAND"},
		{name: "platform role", err: authorization.ErrPlatformRoleRequired, status: http.StatusForbidden, code: "PLATFORM_ROLE_REQUIRED"},
		{name: "team admin", err: authorization.ErrTeamAdminRequired, status: http.StatusForbidden, code: "TEAM_ADMIN_REQUIRED"},
		{name: "user not found", err: identity.ErrUserNotFound, status: http.StatusNotFound, code: "USER_NOT_FOUND"},
		{name: "user inactive", err: command.ErrUserInactive, status: http.StatusForbidden, code: "USER_INACTIVE"},
		{name: "team not found", err: command.ErrTeamNotFound, status: http.StatusNotFound, code: "TEAM_NOT_FOUND"},
		{name: "duplicate slug", err: command.ErrTeamSlugAlreadyExists, status: http.StatusConflict, code: "TEAM_SLUG_ALREADY_EXISTS"},
		{name: "membership active", err: command.ErrMembershipAlreadyActive, status: http.StatusConflict, code: "MEMBERSHIP_ALREADY_ACTIVE"},
		{name: "membership inactive", err: command.ErrMembershipNotActive, status: http.StatusConflict, code: "MEMBERSHIP_NOT_ACTIVE"},
		{name: "idempotency conflict", err: command.ErrIdempotencyConflict, status: http.StatusConflict, code: "OPERATION_IDEMPOTENCY_CONFLICT"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := &fakeCommandService{createErr: tt.err}
			router := newCommandTestRouter(t, commandFixture{commands: service})
			response := performJSONRequest(router, http.MethodPost, "/v1/teams", `{"slug":"platform-team","name":"Platform Team"}`, "Bearer valid-token", map[string][]string{"Idempotency-Key": {"map-" + tt.name}})
			require.Equal(t, tt.status, response.Code)
			requireJSONError(t, response, tt.code)
		})
	}
}

func TestCommandMapsAuthorizationAndRevokeErrorsWithoutLeakingInternals(t *testing.T) {
	t.Run("viewer denied", func(t *testing.T) {
		service := &fakeCommandService{grantErr: authorization.ErrTeamAdminRequired}
		router := newCommandTestRouter(t, commandFixture{commands: service, membershipRole: team.RoleViewer})
		response := performJSONRequest(router, http.MethodPost, "/v1/teams/"+httpTeamID.String()+"/memberships", `{"user_id":"`+uuid.NewString()+`","role":"developer"}`, "Bearer valid-token", map[string][]string{
			"Idempotency-Key": {"viewer-grant"}, "X-Active-Team-Id": {httpTeamID.String()},
		})
		require.Equal(t, http.StatusForbidden, response.Code)
		requireJSONError(t, response, "TEAM_ADMIN_REQUIRED")
	})

	t.Run("stale revoke", func(t *testing.T) {
		service := &fakeCommandService{revokeErr: command.ErrConcurrentModification}
		router := newCommandTestRouter(t, commandFixture{commands: service, membershipRole: team.RoleAdmin})
		path := "/v1/teams/" + httpTeamID.String() + "/memberships/" + httpMemberID.String() + "/revoke"
		response := performJSONRequest(router, http.MethodPost, path, `{"expected_version":1}`, "Bearer valid-token", map[string][]string{
			"Idempotency-Key": {"stale-revoke"}, "X-Active-Team-Id": {httpTeamID.String()}, "X-Request-ID": {"revoke-request"},
		})
		require.Equal(t, http.StatusConflict, response.Code)
		require.Equal(t, "revoke-request", decodeBody(t, response)["request_id"])
		requireJSONError(t, response, "CONCURRENT_MODIFICATION")
	})

	t.Run("internal error redacted", func(t *testing.T) {
		service := &fakeCommandService{revokeErr: errors.New("database password secret")}
		router := newCommandTestRouter(t, commandFixture{commands: service, membershipRole: team.RoleAdmin})
		path := "/v1/teams/" + httpTeamID.String() + "/memberships/" + httpMemberID.String() + "/revoke"
		response := performJSONRequest(router, http.MethodPost, path, `{"expected_version":1}`, "Bearer valid-token", map[string][]string{
			"Idempotency-Key": {"redacted-revoke"}, "X-Active-Team-Id": {httpTeamID.String()},
		})
		require.Equal(t, http.StatusInternalServerError, response.Code)
		requireJSONError(t, response, "INTERNAL_ERROR")
		require.NotContains(t, response.Body.String(), "password")
	})
}

type commandFixture struct {
	repositoryBrowser  *repobrowse.Service
	commands           *fakeCommandService
	projectCommands    httpapi.ProjectCommands
	credentialCommands httpapi.CredentialCommands
	credentials        httpapi.CredentialQueries
	membershipErr      error
	membershipRole     team.Role
	platformRole       team.PlatformRoleBinding
	requireTeamScope   bool
}

func newCommandTestRouter(t *testing.T, input commandFixture) http.Handler {
	t.Helper()
	input.commands.requireTeamScope = input.requireTeamScope
	gin.SetMode(gin.TestMode)
	role := input.membershipRole
	if role == "" {
		role = team.RoleDeveloper
	}
	reader := &fakeReader{
		user:          identity.User{ID: httpUserID, Email: "user@example.com", DisplayName: "User", Status: identity.UserStatusActive, ProfileVersion: 1},
		membershipErr: input.membershipErr,
		platformRole:  input.platformRole,
		membership: team.MembershipContext{
			Team:       team.Team{ID: httpTeamID, Slug: "delivery", Name: "Delivery", Status: team.TeamStatusActive, ConfigVersion: 1},
			Membership: team.Membership{ID: httpMemberID, UserID: httpUserID, TeamID: httpTeamID, Role: role, Status: team.MembershipStatusActive, EffectiveAt: httpNow.Add(-time.Hour)},
		},
	}
	return httpapi.NewRouter(httpapi.Dependencies{
		RepositoryBrowser: input.repositoryBrowser,
		Authenticator:     testkit.Authenticator{Token: "valid-token", Principal: authn.Principal{Subject: httpUserID, AuthenticatedAt: httpNow.Add(-time.Minute)}},
		Identity:          identity.NewService(reader), Teams: team.NewService(reader, testkit.FixedClock{Time: httpNow}),
		Scope:              scope.NewResolver(reader, testkit.FixedClock{Time: httpNow}),
		PlatformRoles:      reader,
		Clock:              testkit.FixedClock{Time: httpNow},
		Readiness:          fakePinger{},
		Commands:           input.commands,
		ProjectCommands:    input.projectCommands,
		CredentialCommands: input.credentialCommands,
		Credentials:        input.credentials,
	})
}

type commandCall struct {
	actor  command.Actor
	key    string
	create command.CreateTeam
	grant  command.GrantMembership
	revoke command.RevokeMembership
}

type fakeCommandService struct {
	operationID      uuid.UUID
	createErr        error
	grantErr         error
	revokeErr        error
	requireTeamScope bool
	createCalls      []commandCall
	grantCalls       []commandCall
	revokeCalls      []commandCall
}

func (s *fakeCommandService) CreateTeam(_ context.Context, actor command.Actor, key string, input command.CreateTeam) (operation.Operation, error) {
	s.createCalls = append(s.createCalls, commandCall{actor: actor, key: key, create: input})
	return operation.Operation{ID: s.operationID}, s.createErr
}

func (s *fakeCommandService) GrantMembership(_ context.Context, actor command.Actor, key string, input command.GrantMembership) (operation.Operation, error) {
	s.grantCalls = append(s.grantCalls, commandCall{actor: actor, key: key, grant: input})
	if s.requireTeamScope && actor.Scope.ScopeType != scope.ScopeTeam {
		return operation.Operation{}, authorization.ErrTeamAdminRequired
	}
	return operation.Operation{ID: s.operationID}, s.grantErr
}

func (s *fakeCommandService) RevokeMembership(_ context.Context, actor command.Actor, key string, input command.RevokeMembership) (operation.Operation, error) {
	s.revokeCalls = append(s.revokeCalls, commandCall{actor: actor, key: key, revoke: input})
	return operation.Operation{ID: s.operationID}, s.revokeErr
}

func performJSONRequest(router http.Handler, method, path, body, authorization string, headers map[string][]string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	if authorization != "" {
		request.Header.Set("Authorization", authorization)
	}
	for name, values := range headers {
		for _, value := range values {
			request.Header.Add(name, value)
		}
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}
