package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/resources"
	"rock/internal/controlplane/scope"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/testkit"
)

type fieldTestStore struct{ firstLoginStore }

func (s *fieldTestStore) FindBrowserSession(context.Context, [32]byte, time.Time) (account.Session, error) {
	return account.Session{UserID: s.credential.User.ID}, nil
}

type fieldTestReader struct {
	ResourceReader
	grant  scope.RequestScope
	reads  int
	revoke bool
}

func (r *fieldTestReader) ResolveTeam(context.Context, scope.TeamRequest) (scope.RequestScope, error) {
	return r.grant, nil
}

func (r *fieldTestReader) Configuration(context.Context, uuid.UUID, string, string, string, uuid.UUID) (resources.Configuration, error) {
	return resources.Configuration{Version: "9", Data: map[string]string{"password": "[redacted]", "username": "[redacted]"}}, nil
}

func (r *fieldTestReader) SecretField(_ context.Context, _ uuid.UUID, _, _ string, _ uuid.UUID, version, key string) (resources.SecretValue, error) {
	r.reads++
	if r.revoke {
		r.grant.MembershipRole = nil
	}
	if version != "9" || key != "password" {
		return resources.SecretValue{}, resources.ErrChanged
	}
	return resources.SecretValue{Value: "  fixture-value\n"}, nil
}

func TestSecretFieldProof(t *testing.T) {
	clock := &testkit.FixedClock{Time: time.Now()}
	user := identity.User{ID: uuid.New(), Status: identity.UserStatusActive, Email: "developer@example.test"}
	const password = "test-login-password"
	hash, err := account.HashPassword(password)
	require.NoError(t, err)
	store := &fieldTestStore{}
	store.credential = account.Credential{User: user, PasswordHash: hash}
	teamID, memberID, role := uuid.New(), uuid.New(), team.RoleDeveloper
	reader := &fieldTestReader{grant: scope.RequestScope{ActorUserID: user.ID, ActiveTeamID: &teamID, MembershipID: &memberID, MembershipRole: &role}}
	h := &secretFields{d: Dependencies{Resources: reader, Scope: reader, Accounts: &account.Service{Store: store, Clock: clock}}, pending: make(map[[32]byte]fieldChallenge)}
	r := gin.New()
	r.Use(requestIDMiddleware(), func(c *gin.Context) {
		c.Set(contextScope, reader.grant)
		c.Set(contextSession, session{User: user})
		c.Next()
	}, requireDevelopment)
	r.POST("/:namespace/secrets/:name/:uid/challenge", h.challenge)
	r.POST("/:namespace/secrets/:name/:uid/reveal", h.reveal)
	path := "/dev/secrets/app/" + uuid.NewString() + "/"
	post := func(action string, input fieldInput, status int) []byte {
		t.Helper()
		body, err := json.Marshal(input)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, path+action, bytes.NewReader(body))
		req.AddCookie(&http.Cookie{Name: browserCookie, Value: base64.RawURLEncoding.EncodeToString(make([]byte, 32))})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, status, w.Code)
		require.NotContains(t, w.Body.String(), password)
		if status != 200 || action != "reveal" {
			require.NotContains(t, w.Body.String(), "fixture-value")
		}
		if status == 200 {
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		}
		return w.Body.Bytes()
	}
	begin := func() fieldInput {
		t.Helper()
		input := fieldInput{Key: "password", Version: "9"}
		var result struct {
			Data fieldInput `json:"data"`
		}
		require.NoError(t, json.Unmarshal(post("challenge", input, 200), &result))
		input.Challenge = result.Data.Challenge
		input.Captcha = string(h.pending[account.HashSession(input.Challenge)].answer)
		require.Len(t, input.Captcha, 5)
		input.Password = password
		return input
	}
	role = team.RoleRelease
	post("challenge", fieldInput{Key: "password", Version: "9"}, 403)
	role = team.RoleDeveloper
	post("challenge", fieldInput{Key: "password", Version: "8"}, 409)
	for _, invalidate := range []func(*fieldInput){
		func(i *fieldInput) { i.Password = "incorrect" },
		func(i *fieldInput) { i.Captcha = "bad" },
		func(i *fieldInput) { i.Key = "username" },
		func(i *fieldInput) { i.Version = "10" },
		func(*fieldInput) { clock.Time = clock.Time.Add(2 * time.Minute) },
	} {
		original := begin()
		changed := original
		invalidate(&changed)
		post("reveal", changed, 422)
		post("reveal", original, 422)
	}
	require.Zero(t, reader.reads)
	valid := begin()
	var result struct {
		Data resources.SecretValue `json:"data"`
	}
	require.NoError(t, json.Unmarshal(post("reveal", valid, 200), &result))
	require.Equal(t, resources.SecretValue{Value: "  fixture-value\n"}, result.Data)
	post("reveal", valid, 422)
	require.Equal(t, 1, reader.reads)
	reader.revoke = true
	post("reveal", begin(), 403)
	require.Equal(t, 2, reader.reads)
}
