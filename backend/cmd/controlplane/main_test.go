package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"rock/internal/controlplane/authn"
	"rock/internal/controlplane/bootstrap"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/testkit"
)

func TestBuildRouterWiresCreateTeamCommand(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	userID := uuid.New()
	db, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared&_foreign_keys=on"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, persistence.AutoMigrateForTest(db))

	repository := persistence.NewRepository(db)
	bootstrapService := bootstrap.NewService(repository, testkit.FixedClock{Time: now})
	manifest := bootstrap.Manifest{PlatformAdmin: true, GrantReference: "runtime-wiring-test"}
	manifest.User.ID = userID
	manifest.User.Email = "platform-admin@example.com"
	manifest.User.DisplayName = "Platform Admin"
	manifest.Team.ID = uuid.New()
	manifest.Team.Slug = "bootstrap-team"
	manifest.Team.Name = "Bootstrap Team"
	_, err = bootstrapService.Apply(context.Background(), manifest)
	require.NoError(t, err)

	router := buildRouter(repository, testkit.Authenticator{
		Token:     "valid-token",
		Principal: authn.Principal{Subject: userID, AuthenticatedAt: now.Add(-time.Minute)},
	}, testkit.FixedClock{Time: now})
	request := httptest.NewRequest(http.MethodPost, "/v1/teams", strings.NewReader(`{"slug":"runtime-team","name":"Runtime Team"}`))
	request.Header.Set("Authorization", "Bearer valid-token")
	request.Header.Set("Idempotency-Key", "runtime-team-create")
	response := httptest.NewRecorder()

	router.ServeHTTP(response, request)

	require.Equal(t, http.StatusOK, response.Code)
	var body struct {
		Data map[string]string `json:"data"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
	require.NotEmpty(t, body.Data["operation_id"])
	require.Len(t, body.Data, 1)
}
