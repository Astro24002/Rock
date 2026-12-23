package httpapi_test

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/httpapi"
	"rock/internal/controlplane/resources"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/testkit"
)

type resourceStub struct {
	httpapi.ResourceReader
	httpapi.ResourceStore
	t                   *testing.T
	uid                 uuid.UUID
	beginErr, finishErr error
	finished            []bool
	calls               int
	err                 error
	afterRead           func()
}

func (r *resourceStub) Namespaces(id uuid.UUID) ([]string, error) {
	r.calls++
	require.Equal(r.t, httpTeamID, id)
	return []string{"dev"}, r.err
}

func (r *resourceStub) List(_ context.Context, id uuid.UUID, ns, kind string) ([]resources.Workload, error) {
	r.calls++
	require.Equal(r.t, httpTeamID, id)
	require.Equal(r.t, "dev", ns)
	require.Equal(r.t, "pods", kind)
	if r.afterRead != nil {
		r.afterRead()
	}
	return []resources.Workload{{Name: "private-pod", UID: r.uid}}, r.err
}

func (r *resourceStub) ListInfrastructure(_ context.Context, id uuid.UUID, ns, kind string) ([]resources.Infrastructure, error) {
	r.calls++
	require.Equal(r.t, httpTeamID, id)
	require.Equal(r.t, "dev", ns)
	require.Equal(r.t, "secrets", kind)
	if r.afterRead != nil {
		r.afterRead()
	}
	return []resources.Infrastructure{{Name: "private-secret", UID: r.uid, Volume: "must-not-appear"}}, r.err
}

func (r *resourceStub) ListEvents(_ context.Context, id uuid.UUID, ns string) ([]resources.Event, error) {
	r.calls++
	require.Equal(r.t, httpTeamID, id)
	require.Equal(r.t, "dev", ns)
	if r.afterRead != nil {
		r.afterRead()
	}
	return []resources.Event{{
		UID: r.uid, DiagnosticEvent: resources.DiagnosticEvent{Type: "Warning", Reason: "BackOff", Count: 2, At: "2026-01-01T00:00:00Z"},
		Object: resources.EventObject{Kind: "pods", Name: "private-pod", UID: httpMemberID},
	}}, r.err
}

func (r *resourceStub) BeginResourceLog(_ context.Context, tid, actor, membership, pod uuid.UUID, ns, container string) (uuid.UUID, error) {
	require.Equal(r.t, httpTeamID, tid)
	require.NotEqual(r.t, uuid.Nil, actor)
	require.NotEqual(r.t, uuid.Nil, membership)
	require.Equal(r.t, r.uid, pod)
	require.Equal(r.t, "dev", ns)
	require.Equal(r.t, "demo", container)
	return r.uid, r.beginErr
}

func (r *resourceStub) FinishResourceLog(_ context.Context, id uuid.UUID, read bool) error {
	require.Equal(r.t, r.uid, id)
	r.finished = append(r.finished, read)
	return r.finishErr
}

func (r *resourceStub) Diagnose(_ context.Context, _ uuid.UUID, ns, kind, name string, uid uuid.UUID, action, container string) (resources.Diagnostic, error) {
	r.calls++
	if r.afterRead != nil {
		r.afterRead()
	}
	return resources.Diagnostic{DiagnosticLog: &resources.DiagnosticLog{Logs: "hidden-output"}}, r.err
}

func TestResourceLogAudit(t *testing.T) {
	failure := errors.New("private-failure")
	for _, tc := range []struct {
		label               string
		role                team.Role
		begin, read, finish error
		revoke              bool
		status, calls       int
		finished            []bool
	}{
		{"ok", team.RoleDeveloper, nil, nil, nil, false, 200, 1, []bool{true}},
		{"viewer", team.RoleViewer, nil, nil, nil, false, 403, 0, []bool{false}},
		{"begin", team.RoleRelease, failure, nil, nil, false, 503, 0, nil},
		{"finish", team.RoleAdmin, nil, nil, failure, false, 503, 1, []bool{true}},
		{"revoked", team.RoleAdmin, nil, nil, nil, true, 403, 1, []bool{false}},
		{"disabled", team.RoleDeveloper, nil, resources.ErrLogsDisabled, nil, false, 403, 1, []bool{false}},
		{"changed", team.RoleRelease, nil, resources.ErrChanged, nil, false, 409, 1, []bool{false}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			stub := &resourceStub{t: t, uid: uuid.New(), err: tc.read, beginErr: tc.begin, finishErr: tc.finish}
			r := newTestRouter(t, fixture{configure: func(reader *fakeReader, d *httpapi.Dependencies) {
				d.Resources, d.ResourceStore = stub, stub
				reader.membership.Membership.Role = tc.role
				if tc.revoke {
					stub.afterRead = func() { reader.membershipErr = team.ErrAccessDenied }
				}
			}})
			path := "/v1/teams/" + httpTeamID.String() + "/resources/namespaces/dev/pods/test/" + stub.uid.String() + "/logs/demo"
			w := performRequest(r, "GET", path, "Bearer valid-token", map[string][]string{"X-Active-Team-Id": {httpTeamID.String()}})
			require.Equal(t, tc.status, w.Code)
			require.Equal(t, tc.calls, stub.calls)
			require.Equal(t, tc.finished, stub.finished)
			require.NotContains(t, w.Body.String(), "private-failure")
			if tc.status != 200 {
				require.NotContains(t, w.Body.String(), "hidden-output")
			}
		})
	}
}

func TestResourceView(t *testing.T) {
	stub := &resourceStub{t: t, uid: uuid.New()}
	r := newTestRouter(t, fixture{configure: func(_ *fakeReader, d *httpapi.Dependencies) { d.Resources = stub }})
	path := "/v1/teams/" + httpTeamID.String() + "/resources/namespaces/dev/"
	get := func(suffix string, status int) string {
		w := performRequest(r, "GET", path+suffix, "Bearer valid-token", map[string][]string{"X-Active-Team-Id": {httpTeamID.String()}})
		require.Equal(t, status, w.Code)
		require.NotContains(t, w.Body.String(), "must-not-appear")
		return w.Body.String()
	}
	uid := stub.uid.String()
	require.Contains(t, get("secrets/private-secret/"+uid+"/yaml", 200), "kind: Secret")
	get("secrets/private-secret/"+uuid.NewString()+"/yaml", 409)
	get("pods/private-pod/"+uid+"/yaml", 200)
	get("pods/x/"+uid+"/logs", 400)
	get("pods/x/"+uid+"/events/demo", 400)
	get("pods/x/bad/metrics", 400)
	get("pods/x/"+uid+"/exec", 400)
	stub.err = resources.ErrMetricsUnavailable
	require.Contains(t, get("pods/x/"+uid+"/metrics", 503), "RESOURCE_METRICS_UNAVAILABLE")
}

func TestInfrastructureResponses(t *testing.T) {
	stub := &resourceStub{t: t}
	r := newTestRouter(t, fixture{configure: func(reader *fakeReader, d *httpapi.Dependencies) {
		d.Resources = stub
		stub.afterRead = func() {
			if stub.calls == 3 {
				reader.membershipErr = team.ErrAccessDenied
			}
		}
	}})
	get := func(status int) string {
		w := performRequest(r, "GET", "/v1/teams/"+httpTeamID.String()+"/resources/namespaces/dev/secrets", "Bearer valid-token", map[string][]string{"X-Active-Team-Id": {httpTeamID.String()}})
		require.Equal(t, status, w.Code)
		if status != 200 {
			require.NotContains(t, w.Body.String(), "private-secret")
		}
		return w.Body.String()
	}
	stub.err = resources.ErrSecretMetadata
	require.Contains(t, get(403), "SECRET_METADATA_DISABLED")
	stub.err = nil
	require.Contains(t, get(200), "private-secret")
	require.Contains(t, get(403), "TEAM_ACCESS_DENIED")
}

func TestNativeResourceRead(t *testing.T) {
	path := "/v1/teams/" + httpTeamID.String() + "/resources/namespaces"
	headers := map[string][]string{"X-Active-Team-Id": {httpTeamID.String()}}
	const token = "Bearer valid-token"
	require.Equal(t, 404, performRequest(newTestRouter(t, fixture{}), "GET", path, token, headers).Code)
	for _, role := range []team.Role{team.RoleViewer, team.RoleDeveloper, team.RoleRelease, team.RoleAdmin} {
		t.Run(string(role), func(t *testing.T) {
			stub := &resourceStub{t: t}
			r := newTestRouter(t, fixture{configure: func(reader *fakeReader, d *httpapi.Dependencies) {
				reader.membership.Membership.Role = role
				d.HeadlampURL = "http://disabled.invalid"
				d.HeadlampDisabled = true
				d.Resources = stub
				stub.afterRead = func() { reader.membershipErr = team.ErrAccessDenied }
			}})
			me := decodeBody(t, performRequest(r, "GET", "/v1/me", token, nil))["data"].(map[string]any)
			require.Equal(t, true, me["native_resources"])
			require.NotContains(t, me, "headlamp")
			require.Equal(t, 404, performRequest(r, "GET", "/headlamp/", token, nil).Code)
			for _, tc := range []struct {
				method, suffix, auth string
				headers              map[string][]string
				status               int
			}{
				{"GET", "", "", headers, 401}, {"GET", "", token, nil, 400},
				{"GET", "", token, map[string][]string{"X-Active-Team-Id": {uuid.NewString()}}, 400},
				{"GET", "/dev/pods?watch=true", token, headers, 400}, {"POST", "/dev/pods", token, headers, 405},
			} {
				require.Equal(t, tc.status, performRequest(r, tc.method, path+tc.suffix, tc.auth, tc.headers).Code)
			}
			require.Zero(t, stub.calls)
			require.Equal(t, []any{"dev"}, decodeBody(t, performRequest(r, "GET", path, token, headers))["data"])
			for range 2 {
				w := performRequest(r, "GET", path+"/dev/pods", token, headers)
				require.Equal(t, 403, w.Code)
				require.NotContains(t, w.Body.String(), "private-pod")
			}
			require.Equal(t, 2, stub.calls, "revoked membership must prevent further reads")
		})
	}
}

func TestResourceResponses(t *testing.T) {
	stub := &resourceStub{t: t}
	r := newTestRouter(t, fixture{configure: func(_ *fakeReader, d *httpapi.Dependencies) { d.Resources = stub }})
	for _, tc := range []struct {
		err    error
		status int
	}{
		{nil, 200}, {resources.ErrKind, 400}, {resources.ErrDenied, 403}, {resources.ErrRBAC, 403},
		{resources.ErrChanged, 409}, {resources.ErrLimit, 413}, {errors.New("private-error"), 503},
	} {
		stub.err = tc.err
		w := performRequest(r, "GET", "/v1/teams/"+httpTeamID.String()+"/resources/namespaces/dev/pods", "Bearer valid-token", map[string][]string{"X-Active-Team-Id": {httpTeamID.String()}})
		require.Equal(t, tc.status, w.Code)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		if tc.err == nil {
			require.Contains(t, w.Body.String(), "private-pod")
			require.Contains(t, w.Body.String(), "observed_at")
		} else {
			require.NotContains(t, w.Body.String(), "private-")
		}
	}
}

func TestResourceNamespaceEvents(t *testing.T) {
	path := "/v1/teams/" + httpTeamID.String() + "/resources/namespaces/dev/events"
	headers := map[string][]string{"X-Active-Team-Id": {httpTeamID.String()}}
	const token = "Bearer valid-token"
	for _, role := range []team.Role{team.RoleViewer, team.RoleDeveloper, team.RoleRelease, team.RoleAdmin} {
		t.Run(string(role), func(t *testing.T) {
			stub := &resourceStub{t: t, uid: uuid.New()}
			r := newTestRouter(t, fixture{configure: func(reader *fakeReader, d *httpapi.Dependencies) {
				reader.membership.Membership.Role = role
				d.Resources = stub
				stub.afterRead = func() {
					if stub.calls == 2 {
						reader.membershipErr = team.ErrAccessDenied
					}
				}
			}})
			w := performRequest(r, "GET", path, token, headers)
			require.Equal(t, 200, w.Code)
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			data := decodeBody(t, w)["data"].(map[string]any)
			require.Len(t, data, 2)
			_, err := time.Parse(time.RFC3339, data["observed_at"].(string))
			require.NoError(t, err)
			require.Equal(t, []any{map[string]any{
				"uid": stub.uid.String(), "at": "2026-01-01T00:00:00Z", "type": "Warning", "reason": "BackOff", "count": float64(2),
				"object": map[string]any{"kind": "pods", "name": "private-pod", "uid": httpMemberID.String()},
			}}, data["items"])
			for range 2 {
				w = performRequest(r, "GET", path, token, headers)
				require.Equal(t, 403, w.Code)
				requireJSONError(t, w, "TEAM_ACCESS_DENIED")
				require.NotContains(t, w.Body.String(), "private-pod")
			}
			require.Equal(t, 2, stub.calls)
		})
	}
}

func TestResourceEventRequests(t *testing.T) {
	stub := &resourceStub{t: t, uid: uuid.New()}
	r := newTestRouter(t, fixture{configure: func(_ *fakeReader, d *httpapi.Dependencies) { d.Resources = stub }})
	path := "/v1/teams/" + httpTeamID.String() + "/resources/namespaces/dev/events"
	headers := map[string][]string{"X-Active-Team-Id": {httpTeamID.String()}}
	const token = "Bearer valid-token"
	require.Equal(t, 401, performRequest(r, "GET", path, "", headers).Code)
	require.Equal(t, 400, performRequest(r, "GET", path, token, nil).Code)
	require.Equal(t, 400, performRequest(r, "GET", path, token, map[string][]string{"X-Active-Team-Id": {uuid.NewString()}}).Code)
	require.Equal(t, 405, performRequest(r, "POST", path, token, headers).Code)
	for _, query := range []string{"?watch=true", "?continue=next", "?fieldSelector=involvedObject.uid%3D" + stub.uid.String()} {
		w := performRequest(r, "GET", path+query, token, headers)
		require.Equal(t, 400, w.Code)
		requireJSONError(t, w, "INVALID_RESOURCE_QUERY")
	}
	for _, action := range []string{"yaml", "logs/app", "topology", "metrics", "events"} {
		w := performRequest(r, "GET", path+"/e/"+stub.uid.String()+"/"+action, token, headers)
		require.Equal(t, 400, w.Code, action)
		requireJSONError(t, w, "INVALID_RESOURCE_KIND")
	}
	require.Zero(t, stub.calls)
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{resources.ErrDenied, 403, "RESOURCE_ACCESS_DENIED"}, {resources.ErrRBAC, 403, "RESOURCE_READER_DENIED"},
		{resources.ErrChanged, 409, "RESOURCE_CHANGED"}, {resources.ErrLimit, 413, "RESOURCE_LIMIT"},
		{errors.New("private-error"), 503, "RESOURCE_UNAVAILABLE"},
	} {
		stub.err = tc.err
		w := performRequest(r, "GET", path, token, headers)
		require.Equal(t, tc.status, w.Code)
		requireJSONError(t, w, tc.code)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		require.NotContains(t, w.Body.String(), "private-")
	}
}

type resourceSessions struct {
	account.Store
	revoked bool
}

func (s *resourceSessions) FindBrowserSession(context.Context, [32]byte, time.Time) (account.Session, error) {
	if s.revoked {
		return account.Session{}, account.ErrInvalidSession
	}
	return account.Session{UserID: httpUserID, ExpiresAt: httpNow.Add(time.Hour)}, nil
}

func TestResourceEventsSessionRevokedDuringRead(t *testing.T) {
	sessions := &resourceSessions{}
	stub := &resourceStub{t: t, uid: uuid.New(), afterRead: func() { sessions.revoked = true }}
	r := newTestRouter(t, fixture{configure: func(_ *fakeReader, d *httpapi.Dependencies) {
		d.Accounts = &account.Service{Store: sessions, Clock: testkit.FixedClock{Time: httpNow}}
		d.Resources = stub
	}})
	path := "/v1/teams/" + httpTeamID.String() + "/resources/namespaces/dev/events"
	w := performRequest(r, "GET", path, "", map[string][]string{
		"Cookie": {"rock_session=" + base64.RawURLEncoding.EncodeToString(make([]byte, 32))}, "X-Active-Team-Id": {httpTeamID.String()},
	})
	require.Equal(t, 1, stub.calls)
	require.Equal(t, 401, w.Code)
	requireJSONError(t, w, "AUTHENTICATION_REQUIRED")
	require.NotContains(t, w.Body.String(), "private-pod")
}
