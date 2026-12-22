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
	"rock/internal/controlplane/account"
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

	hash, err := account.HashPassword("test-password")
	require.NoError(t, err)
	require.NoError(t, repository.EnsureLoginAccount(context.Background(), userID, hash, now))
	accounts := account.Service{Store: repository, Clock: testkit.FixedClock{Time: now}}
	_, raw, err := accounts.Login(context.Background(), manifest.User.Email, "test-password")
	require.NoError(t, err)
	for _, tc := range []struct{ flag, policy string }{
		{"", ""}, {"false", ""}, {"true", ""}, {"true", "/unreadable"},
	} {
		t.Run("navigation/"+tc.flag+tc.policy, func(t *testing.T) {
			t.Setenv("ROCK_HEADLAMP_ENABLED", tc.flag)
			t.Setenv("ROCK_RESOURCE_POLICY_FILE", tc.policy)
			t.Setenv("ROCK_HEADLAMP_URL", "")
			router := buildRouter(repository, nil, testkit.FixedClock{Time: now})
			req := httptest.NewRequest(http.MethodGet, "/v1/me", nil)
			req.AddCookie(&http.Cookie{Name: "rock_session", Value: raw})
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			require.Equal(t, http.StatusOK, w.Code)
			var body struct{ Data map[string]any }
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			require.Equal(t, true, body.Data["native_resources"])
			require.Equal(t, tc.flag != "false", body.Data["headlamp"] == true)
			require.Equal(t, tc.flag != "false", body.Data["headlamp_unconfigured"] == true)
		})
	}
	router := buildRouter(repository, nil, testkit.FixedClock{Time: now})
	request := httptest.NewRequest(http.MethodPost, "/v1/teams", strings.NewReader(`{"slug":"runtime-team","name":"Runtime Team"}`))
	request.AddCookie(&http.Cookie{Name: "rock_session", Value: raw})
	request.Header.Set("Origin", "http://example.com")
	request.Header.Set("X-Rock-CSRF", "1")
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
