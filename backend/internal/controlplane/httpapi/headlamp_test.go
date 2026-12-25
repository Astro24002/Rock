package httpapi_test

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/httpapi"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/testkit"
)

type proxySessions struct {
	account.Store
	expires time.Time
}

var trialSession = base64.RawURLEncoding.EncodeToString(make([]byte, 32))

type noTeamReader struct{ *fakeReader }

func (noTeamReader) ListEffectiveMemberships(context.Context, uuid.UUID, time.Time) ([]team.MembershipContext, error) {
	return nil, nil
}

func (s proxySessions) FindBrowserSession(_ context.Context, hash [32]byte, _ time.Time) (account.Session, error) {
	if hash != account.HashSession(trialSession) {
		return account.Session{}, account.ErrInvalidSession
	}
	return account.Session{UserID: httpUserID, ExpiresAt: s.expires}, nil
}

func TestHeadlampProxy(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("X-Forwarded-User") != httpUserID.String() || r.Host != "rock.test" ||
			r.Header.Get("X-Forwarded-Id-Token") != "fixture-key" || r.Header.Get("X-Forwarded-Proto") != "https" {
			t.Error("missing trusted headers")
		}
		for _, h := range []string{"Cookie", "X-Forwarded-Group", "Authorization", "Impersonate-User", "X-Rock-CSRF"} {
			if r.Header.Get(h) != "" {
				t.Errorf("unexpected header %s", h)
			}
		}
		if r.URL.Path == "/headlamp/out" {
			http.Redirect(w, r, "https://invalid.example/", 302)
			return
		}
		if r.URL.Path == "/headlamp/stream" {
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
			case <-time.After(3 * time.Second):
				t.Error("stream outlived session")
			}
			return
		}
		w.Header().Set("Set-Cookie", "rock_session=bad")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("X-Forwarded-Id-Token", "fixture-key")
		io.WriteString(w, r.URL.RequestURI())
	}))
	defer upstream.Close()
	file := filepath.Join(t.TempDir(), "token")
	reader := &fakeReader{user: identity.User{ID: httpUserID, Status: identity.UserStatusActive}}
	d := httpapi.Dependencies{Identity: identity.NewService(reader), PublicOrigin: "https://rock.test", HeadlampTokenFile: file,
		Accounts: &account.Service{Store: proxySessions{expires: time.Now().Add(time.Hour)}, Clock: testkit.FixedClock{Time: httpNow}}}
	router := httpapi.NewRouter(d)
	request := func(method, path string, headers map[string]string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "https://rock.test"+path, nil)
		r.AddCookie(&http.Cookie{Name: "rock_session", Value: trialSession})
		for h, v := range headers {
			r.Header.Set(h, v)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	require.Equal(t, 404, request("GET", "/headlamp/", nil).Code)
	requireJSONData(t, request("GET", "/v1/me", nil), "headlamp", true)
	requireJSONData(t, request("GET", "/v1/me", nil), "headlamp_unconfigured", true)
	requireJSONData(t, request("GET", "/v1/auth/registration", nil), "enabled", false)
	d.HeadlampURL = upstream.URL
	d.HeadlampDisabled = true
	router = httpapi.NewRouter(d)
	require.NotContains(t, request("GET", "/v1/me", nil).Body.String(), `"headlamp"`)
	require.Equal(t, 404, request("GET", "/headlamp/", nil).Code)
	d.HeadlampDisabled = false
	d.Resources = &resourceStub{t: t}
	d.Teams = team.NewService(noTeamReader{reader}, d.Accounts.Clock)
	router = httpapi.NewRouter(d)
	require.Equal(t, 403, request("GET", "/headlamp/", nil).Code)
	d.Teams = team.NewService(reader, d.Accounts.Clock)
	router = httpapi.NewRouter(d)
	requireJSONData(t, request("GET", "/v1/me", nil), "native_resources", true)
	requireJSONData(t, request("GET", "/v1/me", nil), "headlamp", true)
	requireJSONData(t, request("GET", "/v1/auth/registration", nil), "enabled", false)
	require.Equal(t, 403, request("POST", "/v1/auth/register", nil).Code)
	missing := request("GET", "/headlamp/", nil)
	require.Equal(t, 503, missing.Code)
	require.Equal(t, "missing-token", missing.Header().Get("X-Rock-Headlamp"))
	require.NoError(t, os.WriteFile(file, []byte("fixture-key\n"), 0600))
	require.Equal(t, 401, request("GET", "/headlamp/", map[string]string{"Cookie": ""}).Code)
	require.Equal(t, 401, request("GET", "/headlamp/", map[string]string{"Authorization": "Bearer bad"}).Code)
	require.Equal(t, 403, request("POST", "/headlamp/", nil).Code)
	for _, headers := range []map[string]string{{"Origin": "https://other.test"}, {"Upgrade": "websocket"}, {"Sec-Fetch-Site": "cross-site"}, {"Sec-WebSocket-Protocol": "base64url.bearer.authorization.k8s.io.test"}} {
		require.Equal(t, 403, request("GET", "/headlamp/", headers).Code)
	}
	require.Zero(t, calls.Load())
	resp := request("POST", "/headlamp/clusters/rock/me?demo=1", map[string]string{"Origin": d.PublicOrigin, "X-Forwarded-User": "bad", "X-Forwarded-Group": "bad", "X-Forwarded-Id-Token": "bad", "Impersonate-User": "bad"})
	require.Equal(t, 200, resp.Code)
	require.Equal(t, "/headlamp/clusters/rock/me?demo=1", resp.Body.String())
	for _, h := range []string{"Set-Cookie", "X-Forwarded-Id-Token", "Access-Control-Allow-Origin"} {
		require.Empty(t, resp.Header().Get(h))
	}
	require.Equal(t, "no-store", resp.Header().Get("Cache-Control"))
	require.Equal(t, 503, request("GET", "/headlamp/out", nil).Code)
	d.Accounts.Store = proxySessions{expires: time.Now().Add(300 * time.Millisecond)}
	router = httpapi.NewRouter(d)
	require.Equal(t, 200, request("GET", "/headlamp/stream", nil).Code)
	require.EqualValues(t, 3, calls.Load())
	d.PublicOrigin = ""
	d.Accounts.Store = proxySessions{expires: time.Now().Add(time.Hour)}
	router = httpapi.NewRouter(d)
	require.Equal(t, 403, request("POST", "/headlamp/", map[string]string{"Origin": "https://other.test"}).Code)
	require.Equal(t, 403, request("GET", "/headlamp/", map[string]string{"Upgrade": "websocket"}).Code)
	require.Equal(t, 200, request("POST", "/headlamp/", map[string]string{"Origin": "https://rock.test"}).Code)
	require.EqualValues(t, 4, calls.Load())
}
