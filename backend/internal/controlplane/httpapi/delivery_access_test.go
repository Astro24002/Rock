package httpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/scope"
	"rock/internal/controlplane/team"
)

type deliveryAccessStub struct {
	ProjectCIAccess
	ApplicationQueries
	ApplicationCommands
	plan        delivery.Plan
	inspections int
	inspectErr  error
	submissions int
}

func (s *deliveryAccessStub) DeliveryCatalogue(context.Context, uuid.UUID) ([]credential.DeliveryEnvironment, []credential.DeploymentTarget, error) {
	return []credential.DeliveryEnvironment{{ID: "env", Protection: "test", AccessLevel: "protected"}}, []credential.DeploymentTarget{{
		ID: "target", EnvironmentID: "env", Kind: "kubernetes", Name: "qa", KeyID: "hidden", Ciphertext: []byte("secret"),
		KubeConfig: credential.KubeConfig{Endpoint: "https://private", CAPEM: "certificate", Namespace: "internal", Version: 7},
	}}, nil
}

func (s *deliveryAccessStub) FindOperationByIdempotency(context.Context, uuid.UUID, string) (operation.Operation, error) {
	return operation.Operation{}, gorm.ErrRecordNotFound
}

func (s *deliveryAccessStub) PreviewDeployment(context.Context, uuid.UUID, uuid.UUID, delivery.PlanRequest, time.Time) (delivery.Plan, error) {
	return s.plan, nil
}

func (s *deliveryAccessStub) InspectPlan(context.Context, *delivery.Plan) error {
	s.inspections++
	return s.inspectErr
}

func (s *deliveryAccessStub) RequestDeployment(_ context.Context, _ command.Actor, _ string, in command.RequestDeployment, observed delivery.Plan) (operation.Operation, error) {
	if in.Maintenance == nil || observed.Maintenance == nil {
		return operation.Operation{}, delivery.ErrInvalid
	}
	s.submissions++
	return operation.Operation{ID: uuid.New(), Status: operation.StatusSucceeded}, nil
}

func deliveryContext(role team.Role, method, body string) (*gin.Context, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(method, "/", strings.NewReader(body))
	tid := uuid.New()
	c.Set(contextScope, scope.RequestScope{ActiveTeamID: &tid, MembershipRole: &role})
	c.Set(contextIdempotencyKey, uuid.NewString())
	c.Params = gin.Params{{Key: "binding_id", Value: uuid.NewString()}}
	return c, w
}

func TestDeliveryTargetRedaction(t *testing.T) {
	h := handlers{projectCIAccess: &deliveryAccessStub{}}
	for _, role := range []team.Role{team.RoleRelease, team.Roles(team.RoleDeveloper, team.RoleRelease), team.RoleAdmin, team.Roles(team.RoleAdmin, team.RoleRelease)} {
		c, w := deliveryContext(role, "GET", "")
		h.teamDelivery("list")(c)
		require.Equal(t, 200, w.Code)
		var response struct {
			Data struct {
				Targets      []map[string]any
				Environments []credential.DeliveryEnvironment
			}
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
		require.Len(t, response.Data.Targets, 1)
		require.Equal(t, "protected", response.Data.Environments[0].AccessLevel)
		target := response.Data.Targets[0]
		if role.Has(team.RoleAdmin) {
			require.Equal(t, "https://private", target["endpoint"])
			require.Equal(t, "certificate", target["ca_pem"])
		} else {
			require.Equal(t, map[string]any{"id": "target", "name": "qa", "kind": "kubernetes", "environment_id": "env", "version": float64(7)}, target)
		}
		require.NotContains(t, target, "key_id")
		require.NotContains(t, target, "ciphertext")
	}
}

type approvalFailure struct {
	ApplicationCommands
	err error
}

func (s approvalFailure) PromotionApproval(context.Context, command.Actor, string, delivery.ApprovalAction) (operation.Operation, error) {
	return operation.Operation{Status: operation.StatusFailed}, s.err
}

func TestApprovalCommandErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{delivery.ErrProtected, 403, "APPROVAL_DENIED"},
		{delivery.ErrConflict, 409, "APPROVAL_CONFLICT"},
		{persistence.ErrOperationIdempotencyConflict, 409, "APPROVAL_CONFLICT"},
		{command.ErrTeamNotFound, 404, "TEAM_NOT_FOUND"},
	} {
		h := handlers{appCommands: approvalFailure{err: tc.err}}
		c, w := deliveryContext(team.RoleRelease, "POST", `{"decision":"approve","comment":"reviewed","review_hash":"test"}`)
		c.Params = gin.Params{{Key: "approval_id", Value: uuid.NewString()}}
		h.approvalCommand("decision")(c)
		require.Equal(t, tc.status, w.Code, w.Body.String())
		var response struct{ Error struct{ Code string } }
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
		require.Equal(t, tc.code, response.Error.Code)
	}
}

func TestStagingPreflightRequiresPublisher(t *testing.T) {
	publisher := uuid.New()
	grant := &delivery.PromotionGrant{ID: uuid.New(), Publisher: publisher, ReviewHash: "review"}
	for _, tc := range []struct {
		user       uuid.UUID
		role       team.Role
		protection string
		allowed    bool
	}{
		{publisher, team.RoleRelease, "staging", true},
		{uuid.New(), team.RoleRelease, "staging", false},
		{publisher, team.RoleAdmin, "staging", false},
		{publisher, team.RoleRelease, "production", false},
	} {
		s := &deliveryAccessStub{plan: delivery.Plan{Protection: tc.protection, AccessLevel: "approval", Approval: grant, ExpiresAt: time.Now().Add(time.Minute)}}
		h := handlers{projectCIAccess: s, appQueries: s}
		c, w := deliveryContext(tc.role, "POST", `{"approval_id":"`+grant.ID.String()+`"}`)
		sc := scopeFrom(c)
		sc.ActorUserID = tc.user
		c.Set(contextScope, sc)
		h.deploymentPlan(c)
		if tc.allowed {
			require.Equal(t, 1, s.inspections)
			require.Equal(t, 200, w.Code)
		} else {
			require.Zero(t, s.inspections)
			require.Equal(t, 403, w.Code)
		}
	}
}

func TestDeliveryPreflightBeforeRemote(t *testing.T) {
	for _, tc := range []struct {
		role              team.Role
		level, protection string
		allowed           bool
	}{
		{team.RoleDeveloper, "normal", "test", true},
		{team.RoleAdmin, "normal", "staging", true},
		{team.RoleRelease, "normal", "development", true},
		{team.RoleViewer, "normal", "test", false},
		{team.RoleAdmin, "protected", "test", false},
		{team.RoleDeveloper, "protected", "test", false},
		{team.RoleRelease, "protected", "test", true},
		{team.RoleRelease, "approval", "test", false},
		{team.RoleRelease, "normal", "production", false},
		{team.RoleRelease, "normal", "unknown", false},
	} {
		s := &deliveryAccessStub{plan: delivery.Plan{Protection: tc.protection, AccessLevel: tc.level}, inspectErr: delivery.ErrConflict}
		h := handlers{projectCIAccess: s, appQueries: s, appCommands: s, directDeployments: true}
		c, w := deliveryContext(tc.role, "POST", "{}")
		h.deploymentPlan(c)
		body, err := json.Marshal(delivery.Request{ExpiresAt: time.Now().Add(time.Minute)})
		require.NoError(t, err)
		c, submit := deliveryContext(tc.role, "POST", string(body))
		h.requestDeployment(c)
		if tc.allowed {
			require.Equal(t, 2, s.inspections)
			require.Equal(t, 409, w.Code)
			require.Equal(t, 409, submit.Code)
		} else {
			require.Zero(t, s.inspections)
			require.Equal(t, 403, w.Code)
			require.Equal(t, 403, submit.Code)
		}
	}
}

func TestMaintenanceRoutes(t *testing.T) {
	s := &deliveryAccessStub{plan: delivery.Plan{Protection: "test", AccessLevel: "protected", ExpiresAt: time.Now().Add(time.Minute), Maintenance: &delivery.Maintenance{Action: "restart", BeforeReplicas: 1}}}
	h := handlers{projectCIAccess: s, appQueries: s, appCommands: s}
	r := gin.New()
	role := team.RoleRelease
	tid := uuid.New()
	r.Use(func(c *gin.Context) {
		c.Set(contextScope, scope.RequestScope{ActiveTeamID: &tid, MembershipRole: &role})
	})
	r.POST("/:binding_id/plan", h.deploymentPlan)
	r.POST("/:binding_id/deployments", h.requestDeployment)
	r.POST("/:binding_id/maintenance-plan", func(c *gin.Context) { h.deploymentPlan(c) })
	r.POST("/:binding_id/maintenance", idempotencyKeyMiddleware(), func(c *gin.Context) { h.requestDeployment(c) })
	post := func(route string, body any, key string, status int) string {
		t.Helper()
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/"+uuid.NewString()+"/"+route, strings.NewReader(string(raw)))
		req.Header.Set("Idempotency-Key", key)
		r.ServeHTTP(w, req)
		require.Equal(t, status, w.Code, w.Body.String())
		return w.Body.String()
	}
	in := delivery.PlanRequest{ReleaseID: uuid.New(), ConfigVersion: 1, ExpectedGeneration: 1, Maintenance: &delivery.MaintenanceRequest{Action: "restart"}}
	request := delivery.Request{PlanRequest: in, ExpiresAt: s.plan.ExpiresAt, Reason: "Maintenance window", PlanHash: delivery.Hash(s.plan)}
	post("plan", in, "", 400)
	post("deployments", request, "key", 400)
	post("maintenance", request, "", 400)
	post("maintenance", request, "key", 403)
	require.Zero(t, s.inspections)
	require.Contains(t, post("maintenance-plan", in, "", 200), `"execution_enabled":false`)
	h.directDeployments = true
	role = team.RoleDeveloper
	post("maintenance-plan", in, "", 403)
	require.Equal(t, 1, s.inspections)
	role = team.RoleRelease
	s.inspectErr = delivery.ErrReplicaManaged
	require.Contains(t, post("maintenance", request, "key", 409), "REPLICAS_MANAGED")
	s.inspectErr = nil
	post("maintenance", request, "key", 202)
	require.Equal(t, 1, s.submissions)
}
