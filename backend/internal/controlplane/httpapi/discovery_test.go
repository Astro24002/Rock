package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/authn"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/httpapi"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/scope"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/testkit"
)

var _ httpapi.DiscoveryStore = (*persistence.ProjectCIStore)(nil)

type discoveryStub struct {
	actor delivery.DiscoveryActor
	id    uuid.UUID
	key   string
	err   error
}

func (s *discoveryStub) PreviewDiscovery(_ context.Context, a delivery.DiscoveryActor, id uuid.UUID) (delivery.DiscoveryPreview, error) {
	s.actor, s.id = a, id
	return delivery.DiscoveryPreview{DiscoverySource: delivery.DiscoverySource{TargetID: id, ReadOnly: true}}, s.err
}

func (s *discoveryStub) ListDiscoveryImports(_ context.Context, a delivery.DiscoveryActor) ([]delivery.DiscoveryImport, error) {
	s.actor = a
	return []delivery.DiscoveryImport{}, s.err
}

func (s *discoveryStub) ImportDiscovery(_ context.Context, a delivery.DiscoveryActor, key string, in delivery.DiscoveryRequest) (delivery.DiscoveryImport, error) {
	s.actor, s.key, s.id = a, key, in.TargetID
	return delivery.DiscoveryImport{ApplicationID: in.ApplicationID}, s.err
}

func (s *discoveryStub) RemoveDiscoveryImport(_ context.Context, a delivery.DiscoveryActor, key string, id uuid.UUID) error {
	s.actor, s.key, s.id = a, key, id
	return s.err
}

func (s *discoveryStub) Handover(_ context.Context, a delivery.DiscoveryActor, key string, id uuid.UUID, in delivery.HandoverRequest) (delivery.Handover, error) {
	s.actor, s.key, s.id = a, key, id
	return delivery.Handover{PlanHash: in.PlanHash}, s.err
}

func TestDiscoveryHTTP(t *testing.T) {
	s := &discoveryStub{}
	reader := &fakeReader{user: identity.User{ID: httpUserID, Status: identity.UserStatusActive}, membership: team.MembershipContext{
		Team: team.Team{ID: httpTeamID}, Membership: team.Membership{ID: httpMemberID, UserID: httpUserID, TeamID: httpTeamID, Role: team.RoleRelease},
	}}
	router := httpapi.NewRouter(httpapi.Dependencies{Authenticator: testkit.Authenticator{Token: "valid-token", Principal: authn.Principal{Subject: httpUserID, AuthenticatedAt: httpNow}},
		Identity: identity.NewService(reader), Scope: scope.NewResolver(reader, testkit.FixedClock{Time: httpNow}), DiscoveryStore: s})
	headers := map[string][]string{"X-Active-Team-Id": {httpTeamID.String()}}
	request := func(method, path, body string, status int) any {
		t.Helper()
		w := performJSONRequest(router, method, "/v1/teams/"+httpTeamID.String()+"/discovery/"+path, body, "Bearer valid-token", headers)
		require.Equal(t, status, w.Code, w.Body.String())
		require.NotContains(t, w.Body.String(), "private-error")
		if status == 200 {
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		}
		return decodeBody(t, w)["data"]
	}
	id := uuid.New()
	target := "targets/" + id.String()
	remove := "imports/" + id.String()
	for _, role := range []team.Role{team.RoleViewer, team.RoleDeveloper, team.RoleRelease} {
		reader.membership.Membership.Role = role
		request("GET", target+"?read_only=true", "", 403)
		request("GET", "imports", "", 403)
		request("POST", "imports", "{}", 403)
		request("DELETE", remove, "", 403)
		request("POST", remove+"/handover", "{}", 403)
		request("POST", remove+"/approve", "{}", 403)
	}
	reader.membership.Membership.Role = team.Roles(team.RoleAdmin, team.RoleRelease)
	request("DELETE", remove, "", 400)
	request("POST", remove+"/handover", `{"confirm":true}`, 400)
	request("POST", "imports", "{}", 400)
	headers["Idempotency-Key"] = []string{"key"}
	for _, suffix := range []string{"", "?read_only=false", "?read_only=true&namespace=other", "?read_only=true&read_only=false"} {
		request("GET", target+suffix, "", 400)
	}
	in := delivery.DiscoveryRequest{ApplicationID: uuid.New(), TargetID: id, TargetVersion: 4, UID: uuid.New(), Name: "api", PreviewHash: delivery.Hash("preview"), ReadOnly: true}
	b, err := json.Marshal(in)
	require.NoError(t, err)
	for _, body := range []string{strings.Replace(string(b), "true", "false", 1), string(b) + "{}", `{"endpoint":"https://invalid",` + string(b[1:]), strings.Repeat(" ", 4096) + string(b)} {
		request("POST", "imports", body, 400)
	}
	require.Zero(t, s.actor)
	approve := `{"confirm":true,"plan_hash":"` + delivery.Hash("plan") + `"}`
	request("POST", remove+"/approve", `{"confirm":true}`, 400)
	request("POST", remove+"/handover", approve, 400)
	request("POST", remove+"/handover", `{"confirm":false}`, 400)
	request("POST", remove+"/handover", `{"confirm":true,"uid":"override"}`, 400)
	request("POST", remove+"/handover", `{"confirm":true}`, 200)
	request("POST", remove+"/approve", approve, 200)
	require.Equal(t, id, s.id)
	s.err = delivery.ErrProtected
	request("POST", remove+"/approve", approve, 403)
	s.err = nil
	data := request("GET", target+"?read_only=true", "", 200).(map[string]any)
	require.Equal(t, true, data["read_only"])
	require.Equal(t, id.String(), data["target_id"])
	require.Equal(t, delivery.DiscoveryActor{TeamID: httpTeamID, UserID: httpUserID, MembershipID: httpMemberID}, s.actor)
	require.Equal(t, []any{}, request("GET", "imports", "", 200))
	data = request("POST", "imports", string(b), 200).(map[string]any)
	require.Equal(t, in.ApplicationID.String(), data["application_id"])
	require.Equal(t, "key", s.key)
	headers["Idempotency-Key"] = []string{"unlink"}
	require.Equal(t, map[string]any{}, request("DELETE", remove, "", 200))
	require.Equal(t, "unlink", s.key)
	require.Equal(t, id, s.id)
	s.err = delivery.ErrConflict
	request("POST", "imports", string(b), 409)
	s.err = errors.New("private-error")
	request("GET", "imports", "", 503)
}
