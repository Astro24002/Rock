package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"image/png"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/testkit"
)

type firstLoginStore struct {
	account.Store
	credential account.Credential
	sessions   int
}

func (s *firstLoginStore) FindLoginCredential(context.Context, string) (account.Credential, error) {
	return s.credential, nil
}

func (s *firstLoginStore) ChangeLoginPassword(_ context.Context, id uuid.UUID, version int, hash string, _ time.Time) error {
	if id != s.credential.User.ID || version != s.credential.Version {
		return account.ErrInvalidCredentials
	}
	s.credential.Version++
	s.credential.PasswordHash = hash
	return nil
}

func (s *firstLoginStore) SaveBrowserSession(context.Context, account.Session) error {
	s.sessions++
	return nil
}

func TestInitialPasswordChallenge(t *testing.T) {
	clock := &testkit.FixedClock{Time: time.Now()}
	hash, err := account.HashPassword("initial-test")
	require.NoError(t, err)
	store := &firstLoginStore{credential: account.Credential{
		User:         identity.User{ID: uuid.New(), Email: account.DefaultAdminEmail, ResourceUsername: "admin", Status: identity.UserStatusActive},
		PasswordHash: "initial:" + hash, Version: 1,
	}}
	h := &loginHandlers{handlers: handlers{accounts: &account.Service{Store: store, Clock: clock}}, pending: make(map[[32]byte]initialChange)}
	r := gin.New()
	r.POST("/login", h.login)
	r.POST("/change", h.initialPassword)
	post := func(path string, data gin.H, origin string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(data)
		req := httptest.NewRequest("POST", path, bytes.NewReader(body))
		req.Header.Set("Origin", origin)
		req.Header.Set("X-Rock-CSRF", "1")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	const origin = "http://example.com"
	challenge := func(w *httptest.ResponseRecorder, code string) string {
		t.Helper()
		require.Empty(t, w.Result().Cookies())
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		var result struct {
			Error errorDetail `json:"error"`
			Data  struct {
				Token string `json:"change_token"`
				Image []byte `json:"captcha_png"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
		require.Equal(t, code, result.Error.Code)
		require.NotEmpty(t, result.Data.Token)
		_, err := png.Decode(bytes.NewReader(result.Data.Image))
		require.NoError(t, err)
		return result.Data.Token
	}
	begin := func() string {
		return challenge(post("/login", gin.H{"email": "admin", "password": "initial-test"}, origin), "PASSWORD_CHANGE_REQUIRED")
	}
	answer := func(token string) string { return string(h.pending[account.HashSession(token)].answer) }
	require.Equal(t, 400, post("/login", gin.H{"email": "admin", "password": "initial-test", "new_password": "cannot-skip"}, origin).Code)
	token := begin()
	clock.Time = clock.Time.Add(4 * time.Minute)
	rotated := challenge(post("/change", gin.H{"change_token": token, "refresh": true}, origin), "")
	require.NotEqual(t, token, rotated)
	require.Equal(t, 401, post("/change", gin.H{"change_token": token, "refresh": true}, origin).Code)
	clock.Time = clock.Time.Add(time.Minute)
	require.Equal(t, 401, post("/change", gin.H{"change_token": rotated, "refresh": true}, origin).Code)
	token = begin()
	for i := 0; i < 4; i++ {
		token = challenge(post("/change", gin.H{"change_token": token, "captcha": "bad"}, origin), "INVALID_CAPTCHA")
	}
	require.Equal(t, 401, post("/change", gin.H{"change_token": token}, origin).Code)
	token = begin()
	require.Equal(t, 403, post("/change", gin.H{"change_token": token, "refresh": true}, "https://other.invalid").Code)
	token = challenge(post("/change", gin.H{"change_token": token, "captcha": answer(token), "new_password": "initial-test"}, origin), "INVALID_NEW_PASSWORD")
	require.Zero(t, store.sessions)
	input := gin.H{"change_token": token, "captcha": answer(token), "new_password": "updated-test"}
	responses := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { responses <- post("/change", input, origin) }()
	}
	first, second := <-responses, <-responses
	require.ElementsMatch(t, []int{200, 401}, []int{first.Code, second.Code})
	require.Equal(t, 1, len(first.Result().Cookies())+len(second.Result().Cookies()))
	require.Equal(t, 1, store.sessions)
	require.Equal(t, 401, post("/change", input, origin).Code)
	require.Equal(t, 401, post("/login", gin.H{"email": "admin", "password": "initial-test"}, origin).Code)
	require.Equal(t, 200, post("/login", gin.H{"email": "admin", "password": "updated-test"}, origin).Code)
}
