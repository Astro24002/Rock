package persistence

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/websocket"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/workspace"
	"rock/internal/controlplane/workspaceaccess"
	"rock/internal/controlplane/workspaceruntime"
)

func accessRuntimeJSON(t *testing.T, value workspace.Runtime) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	require.NoError(t, err)
	return data
}

func accessFixture(t *testing.T) (*Repository, *workspaceaccess.Service, workspace.Workspace) {
	t.Helper()
	repo, w, _ := runtimeFixture(t)
	w.Status = workspace.StatusReady
	w.Runtime = workspace.Runtime{Backend: "docker", InstanceID: strings.Repeat("c", 64), GatewayNamespace: "test", IDEReady: true, SSHReady: true, CodeReady: true, VolumeReady: true}
	now := time.Now().UTC()
	w.Runtime.Health = &workspace.Health{Status: "healthy", CheckedAt: &now}
	data := accessRuntimeJSON(t, w.Runtime)
	require.NoError(t, repo.db.Model(&workspaceRow{}).Where("id = ?", w.ID.String()).Updates(map[string]any{"status": w.Status, "runtime_details": data}).Error)
	cfg := workspaceaccess.Config{URLTemplate: "http://{workspace_id}.localhost:8093", ControlOrigin: "http://127.0.0.1:8090", Namespace: "test"}
	require.NoError(t, cfg.Validate())
	return repo, &workspaceaccess.Service{Store: repo, Config: cfg}, w
}

func TestWorkspaceLifecycleRevokesAccessEvenForLateCredentialsOnSameInstance(t *testing.T) {
	repo, service, w := accessFixture(t)
	ctx, now := context.Background(), time.Now().UTC()
	ticket, err := service.Issue(ctx, w.OwnerUserID, w.TeamID, w.ProjectID, w.ID, now.Add(time.Hour))
	require.NoError(t, err)
	grant, session, err := service.Exchange(ctx, w.ID, ticket.Ticket)
	require.NoError(t, err)
	require.ErrorIs(t, repo.QueueWorkspaceAction(ctx, w, w.Version+99, workspace.ActionPause, now), ErrWorkspaceVersionConflict)
	_, _, _, err = service.Resolve(ctx, w.ID, session)
	require.NoError(t, err, "rejected CAS must not revoke an active session")
	require.NoError(t, repo.QueueWorkspaceAction(ctx, w, w.Version, workspace.ActionPause, now))
	_, _, _, err = service.Resolve(ctx, w.ID, session)
	require.ErrorIs(t, err, workspaceaccess.ErrInvalidCredential)
	_, err = service.Issue(ctx, w.OwnerUserID, w.TeamID, w.ProjectID, w.ID, now.Add(time.Hour))
	require.ErrorIs(t, err, workspaceaccess.ErrNotReady)
	current, err := repo.FindWorkspace(ctx, w.ID)
	require.NoError(t, err)
	current.Runtime.IDEReady = true
	current.Runtime.Health = w.Runtime.Health
	require.NoError(t, repo.db.Model(&workspaceRow{}).Where("id = ?", w.ID.String()).Updates(map[string]any{"status": workspace.StatusReady, "runtime_details": accessRuntimeJSON(t, current.Runtime)}).Error)
	// Simulate an exchange begun before pause but committed after revocation.
	lateTicket, err := workspaceaccess.Token()
	require.NoError(t, err)
	lateSession, err := workspaceaccess.Token()
	require.NoError(t, err)
	grant.Hash = workspaceaccess.Hash(lateTicket)
	grant.ExpiresAt = now.Add(time.Minute)
	require.NoError(t, repo.SaveWorkspaceTicket(ctx, grant, now))
	_, err = repo.ExchangeWorkspaceTicket(ctx, grant.Hash, w.ID, workspaceaccess.Hash(lateSession), now)
	require.NoError(t, err)
	_, _, _, err = service.Resolve(ctx, w.ID, lateSession)
	require.ErrorIs(t, err, workspaceaccess.ErrInvalidCredential, "same instance ID must not reactivate an old generation")
	grant.Hash = workspaceaccess.Hash(lateTicket)
	require.NoError(t, repo.SaveWorkspaceTicket(ctx, grant, now))
	_, _, err = service.Exchange(ctx, w.ID, lateTicket)
	require.ErrorIs(t, err, workspaceaccess.ErrInvalidCredential)
}

func TestWorkspaceAccessSingleUseScopeExpiryAndRevocation(t *testing.T) {
	repo, service, w := accessFixture(t)
	ctx := context.Background()
	issue := func() workspaceaccess.Ticket {
		value, err := service.Issue(ctx, w.OwnerUserID, w.TeamID, w.ProjectID, w.ID, time.Now().Add(10*time.Minute))
		require.NoError(t, err)
		return value
	}
	ticket := issue()
	_, _, err := service.Exchange(ctx, uuid.New(), ticket.Ticket)
	require.ErrorIs(t, err, workspaceaccess.ErrInvalidCredential)
	grant, session, err := service.Exchange(ctx, w.ID, ticket.Ticket)
	require.NoError(t, err)
	require.LessOrEqual(t, time.Until(grant.ExpiresAt), 10*time.Minute)
	_, _, err = service.Exchange(ctx, w.ID, ticket.Ticket)
	require.ErrorIs(t, err, workspaceaccess.ErrInvalidCredential)
	_, target, path, err := service.Resolve(ctx, w.ID, session)
	require.NoError(t, err)
	require.Equal(t, w.Name+":8080", target.Host)
	require.Equal(t, "/", path)
	_, _, _, err = service.Resolve(ctx, uuid.New(), session)
	require.ErrorIs(t, err, workspaceaccess.ErrInvalidCredential)
	var row workspaceSessionRow
	require.NoError(t, repo.db.First(&row).Error)
	require.Equal(t, workspaceaccess.Hash(session), row.Hash)
	require.NotEqual(t, session, row.Hash)
	// A valid session cannot outlive membership revocation.
	require.NoError(t, repo.db.Model(&membershipRow{}).Where("user_id = ?", w.OwnerUserID.String()).Update("status", team.MembershipStatusRevoked).Error)
	_, _, _, err = service.Resolve(ctx, w.ID, session)
	require.ErrorIs(t, err, workspaceaccess.ErrDenied)
	_, err = service.Issue(ctx, w.OwnerUserID, w.TeamID, w.ProjectID, w.ID, time.Now().Add(time.Hour))
	require.ErrorIs(t, err, workspaceaccess.ErrDenied)
	require.NoError(t, repo.db.Model(&membershipRow{}).Where("user_id = ?", w.OwnerUserID.String()).Update("status", team.MembershipStatusActive).Error)
	// The same user cannot accidentally connect a credential to a new runtime instance.
	w.Runtime.InstanceID = strings.Repeat("d", 64)
	require.NoError(t, repo.db.Model(&workspaceRow{}).Where("id = ?", w.ID.String()).Update("runtime_details", accessRuntimeJSON(t, w.Runtime)).Error)
	_, _, _, err = service.Resolve(ctx, w.ID, session)
	require.ErrorIs(t, err, workspaceaccess.ErrInvalidCredential)
	expired := issue()
	require.NoError(t, repo.db.Model(&workspaceTicketRow{}).Where("hash = ?", workspaceaccess.Hash(expired.Ticket)).Update("expires_at", time.Now().Add(-time.Second)).Error)
	_, _, err = service.Exchange(ctx, w.ID, expired.Ticket)
	require.ErrorIs(t, err, workspaceaccess.ErrInvalidCredential)
}

func TestWorkspaceAccessOwnerAndAdministratorOnly(t *testing.T) {
	repo, s, w := accessFixture(t)
	ctx := context.Background()
	for _, role := range []team.Role{team.RoleDeveloper, team.RoleViewer, team.RoleAdmin} {
		u := seedUser(t, repo.db, identity.UserStatusActive, string(role)+"-access@example.com")
		seedMembership(t, repo.db, u.ID, w.TeamID.String(), role, team.MembershipStatusActive, time.Now().Add(-time.Minute), nil)
		_, err := s.Issue(ctx, uuid.MustParse(u.ID), w.TeamID, w.ProjectID, w.ID, time.Now().Add(time.Hour))
		if role == team.RoleAdmin {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, workspaceaccess.ErrDenied)
		}
	}
	_, err := s.Issue(ctx, w.OwnerUserID, uuid.New(), w.ProjectID, w.ID, time.Now().Add(time.Hour))
	require.ErrorIs(t, err, workspaceaccess.ErrDenied)
	require.NoError(t, repo.db.Model(&workspaceRow{}).Where("id = ?", w.ID.String()).Update("status", workspace.StatusPaused).Error)
	_, err = s.Issue(ctx, w.OwnerUserID, w.TeamID, w.ProjectID, w.ID, time.Now().Add(time.Hour))
	require.ErrorIs(t, err, workspaceaccess.ErrNotReady)
}

type kubeAddressResolver func(context.Context, workspace.Workspace, devenvironment.Configuration) (string, error)

func (f kubeAddressResolver) ResolveAddress(ctx context.Context, w workspace.Workspace, cfg devenvironment.Configuration) (string, error) {
	return f(ctx, w, cfg)
}

func TestKubernetesWorkspaceGatewayRevalidatesAddressAfterDial(t *testing.T) {
	repo, service, w := accessFixture(t)
	w.Runtime.Backend, w.Runtime.Namespace, w.Runtime.GatewayNamespace = "kubernetes", "rock-development", "rock-development"
	w.Runtime.InstanceID, w.Runtime.VolumeUID, w.Runtime.NetworkPolicyUID = uuid.NewString(), uuid.NewString(), uuid.NewString()
	require.NoError(t, repo.db.Model(&workspaceRow{}).Where("id = ?", w.ID.String()).Update("runtime_details", accessRuntimeJSON(t, w.Runtime)).Error)
	_, err := service.Issue(context.Background(), w.OwnerUserID, w.TeamID, w.ProjectID, w.ID, time.Now().Add(time.Hour))
	require.ErrorIs(t, err, workspaceaccess.ErrNotReady)
	service.Config.KubernetesRuntime = &workspaceruntime.KubernetesOptions{Namespace: "rock-development"}
	var changed, changeOnDial atomic.Bool
	service.KubernetesResolver = kubeAddressResolver(func(_ context.Context, resolved workspace.Workspace, _ devenvironment.Configuration) (string, error) {
		if resolved.Runtime.InstanceID != w.Runtime.InstanceID {
			return "", workspaceaccess.ErrNotReady
		}
		if changed.Load() {
			return "10.20.30.41", nil
		}
		return "10.20.30.40", nil
	})
	ticket, err := service.Issue(context.Background(), w.OwnerUserID, w.TeamID, w.ProjectID, w.ID, time.Now().Add(time.Hour))
	require.NoError(t, err)
	_, session, err := service.Exchange(context.Background(), w.ID, ticket.Ticket)
	require.NoError(t, err)
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") != "" || strings.Contains(r.Header.Get("Cookie"), "rock_ide_") {
			out.WriteHeader(http.StatusForbidden)
			return
		}
		out.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	upstreamURL, err := url.Parse(upstream.URL)
	require.NoError(t, err)
	gateway := workspaceaccess.NewGateway(service)
	gateway.Transport = &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != "10.20.30.40:8080" {
			return nil, workspaceaccess.ErrNotReady
		}
		conn, err := (&net.Dialer{}).DialContext(ctx, network, upstreamURL.Host)
		if changeOnDial.Load() {
			changed.Store(true)
		}
		return conn, err
	}}
	server := httptest.NewServer(gateway)
	defer server.Close()
	origin, err := url.Parse(service.Config.Origin(w.ID))
	require.NoError(t, err)
	call := func() int {
		request, err := http.NewRequest(http.MethodGet, server.URL+"/", nil)
		require.NoError(t, err)
		request.Host = origin.Host
		request.AddCookie(&http.Cookie{Name: "rock_ide_" + strings.ReplaceAll(w.ID.String(), "-", ""), Value: session})
		request.Header.Set("Authorization", "Bearer must-not-leak")
		response, err := server.Client().Do(request)
		require.NoError(t, err)
		defer response.Body.Close()
		return response.StatusCode
	}
	require.Equal(t, http.StatusOK, call())
	changeOnDial.Store(true)
	require.Equal(t, http.StatusBadGateway, call())
	require.EqualValues(t, 1, requests.Load(), "replacement address must be rejected before sending request bytes")
}

func TestWorkspaceGatewayHTTPAndWebSocketDoNotExposePlatformCredentials(t *testing.T) {
	_, s, w := accessFixture(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/socket" {
			websocket.Handler(func(conn *websocket.Conn) {
				for {
					var message string
					if websocket.Message.Receive(conn, &message) != nil {
						return
					}
					if websocket.Message.Send(conn, "echo:"+message) != nil {
						return
					}
				}
			}).ServeHTTP(response, r)
			return
		}
		if r.Header.Get("Authorization") != "" || strings.Contains(r.Header.Get("Cookie"), "rock_ide_") || r.Header.Get("X-Rock-Actor") != "" {
			response.WriteHeader(500)
			return
		}
		response.Header().Add("Set-Cookie", "rock_ide_evil=bad; Path=/")
		response.Header().Add("Set-Cookie", "ide=ok; Path=/")
		response.Header().Add("Set-Cookie", "parent=bad; Domain=localhost; Path=/")
		response.Header().Set("Access-Control-Allow-Origin", "*")
		_, _ = io.WriteString(response, r.URL.RequestURI())
	}))
	defer upstream.Close()
	upstreamURL, _ := url.Parse(upstream.URL)
	gateway := workspaceaccess.NewGateway(s)
	gateway.Transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", upstreamURL.Host)
	}}
	server := httptest.NewServer(gateway)
	defer server.Close()
	origin := s.Config.Origin(w.ID)
	parsed, _ := url.Parse(origin)
	call := func(method, path, body, requestOrigin string, cookie *http.Cookie) *http.Response {
		r, err := http.NewRequest(method, server.URL+path, strings.NewReader(body))
		require.NoError(t, err)
		r.Host = parsed.Host
		if requestOrigin != "" {
			r.Header.Set("Origin", requestOrigin)
		}
		if method == "POST" {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		r.Header.Set("Authorization", "Bearer must-not-leak")
		r.Header.Set("X-Rock-Actor", "spoofed")
		client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		response, err := client.Do(r)
		require.NoError(t, err)
		return response
	}
	r := call("GET", "/", "", "", nil)
	require.Equal(t, 401, r.StatusCode)
	r.Body.Close()
	ticket, err := s.Issue(context.Background(), w.OwnerUserID, w.TeamID, w.ProjectID, w.ID, time.Now().Add(time.Hour))
	require.NoError(t, err)
	body := url.Values{"ticket": {ticket.Ticket}}.Encode()
	r = call("POST", "/_rock/connect", body, "https://evil.example", nil)
	require.Equal(t, 403, r.StatusCode)
	r.Body.Close()
	r = call("POST", "/_rock/connect", body, s.Config.ControlOrigin, nil)
	require.Equal(t, 303, r.StatusCode)
	require.Equal(t, "/", r.Header.Get("Location"))
	require.Len(t, r.Cookies(), 1)
	cookie := r.Cookies()[0]
	require.True(t, cookie.HttpOnly)
	require.Empty(t, cookie.Domain)
	r.Body.Close()
	r = call("POST", "/_rock/connect", body, s.Config.ControlOrigin, nil)
	require.Equal(t, 401, r.StatusCode)
	r.Body.Close()
	r = call("GET", "/assets/app.js?q=1", "", "", cookie)
	require.Equal(t, 200, r.StatusCode)
	data, err := io.ReadAll(r.Body)
	require.NoError(t, err)
	r.Body.Close()
	require.Equal(t, "/assets/app.js?q=1", string(data))
	require.Len(t, r.Cookies(), 1)
	require.Equal(t, "ide", r.Cookies()[0].Name)
	require.Empty(t, r.Header.Get("Access-Control-Allow-Origin"))
	r = call("POST", "/write", "", "https://evil.example", cookie)
	require.Equal(t, 403, r.StatusCode)
	r.Body.Close()
	config, err := websocket.NewConfig("ws://"+parsed.Host+"/socket", origin)
	require.NoError(t, err)
	config.Header.Set("Cookie", cookie.String())
	serverURL, _ := url.Parse(server.URL)
	connection, err := net.Dial("tcp", serverURL.Host)
	require.NoError(t, err)
	conn, err := websocket.NewClient(config, connection)
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, websocket.Message.Send(conn, "hello"))
	var reply string
	require.NoError(t, websocket.Message.Receive(conn, &reply))
	require.Equal(t, "echo:hello", reply)
	r = call("POST", "/_rock/logout", "", origin, cookie)
	require.Equal(t, 204, r.StatusCode)
	r.Body.Close()
	r = call("GET", "/", "", "", cookie)
	require.Equal(t, 401, r.StatusCode)
	r.Body.Close()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(15*time.Second)))
	require.Error(t, websocket.Message.Receive(conn, &reply), "logout must terminate an established IDE socket")
}
