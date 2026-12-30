package httpapi_test

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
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

func (r *resourceStub) Submit(_ context.Context, id, actor, member uuid.UUID, ns string, input resources.CreationRequest, check func() error) (resources.CreationResult, error) {
	r.calls++
	require.Equal(r.t, httpTeamID, id)
	require.NotEqual(r.t, uuid.Nil, actor)
	require.NotEqual(r.t, uuid.Nil, member)
	require.Equal(r.t, "dev", ns)
	require.NoError(r.t, check())
	return resources.CreationResult{}, r.err
}

func TestResourceCreationAccess(t *testing.T) {
	const body = `{"documents":[{}]}`
	const checked = `{"documents":[{}],"plan_id":"afa24ef2-86e5-43ac-9700-48bb753ca24c"}`
	for _, tc := range []struct {
		role          team.Role
		path, payload string
		status, calls int
	}{
		{team.RoleDeveloper, "preflight", body, 200, 1},
		{team.RoleDeveloper, "create", checked, 200, 1},
		{team.RoleRelease, "preflight", body, 403, 0},
		{team.RoleViewer, "preflight", body, 403, 0},
		{team.RoleRelease, "create", checked, 403, 0},
		{team.RoleViewer, "create", checked, 403, 0},
		{team.RoleAdmin, "create", body, 400, 0},
		{team.RoleAdmin, "preflight", checked, 400, 0},
		{team.RoleAdmin, "create?force=true", checked, 400, 0},
		{team.RoleAdmin, "preflight", body, 200, 1},
		{team.RoleAdmin, "create", checked, 200, 1},
	} {
		stub := &resourceStub{t: t}
		r := newTestRouter(t, fixture{configure: func(reader *fakeReader, d *httpapi.Dependencies) {
			d.Resources, d.ResourceStore, d.ResourceCreator = stub, stub, stub
			reader.membership.Membership.Role = tc.role
		}})
		path := "/v1/teams/" + httpTeamID.String() + "/resources/namespaces/dev/" + tc.path
		w := performJSONRequest(r, "POST", path, tc.payload, "Bearer valid-token", map[string][]string{"X-Active-Team-Id": {httpTeamID.String()}})
		require.Equal(t, tc.status, w.Code, "%s %s: %s", tc.role, tc.path, w.Body.String())
		require.Equal(t, tc.calls, stub.calls)
	}
}

func TestResourceCreationDenialReasons(t *testing.T) {
	for cause, code := range map[error]string{
		resources.ErrCreationProtected: "RESOURCE_CREATE_PROTECTED",
		resources.ErrDenied:            "RESOURCE_CREATE_DENIED",
	} {
		stub := &resourceStub{t: t, err: cause}
		r := newTestRouter(t, fixture{configure: func(reader *fakeReader, d *httpapi.Dependencies) {
			d.Resources, d.ResourceStore, d.ResourceCreator = stub, stub, stub
			reader.membership.Membership.Role = team.RoleAdmin
		}})
		path := "/v1/teams/" + httpTeamID.String() + "/resources/namespaces/dev/preflight"
		w := performJSONRequest(r, "POST", path, `{"documents":[{}]}`, "Bearer valid-token", map[string][]string{"X-Active-Team-Id": {httpTeamID.String()}})
		require.Equal(t, 403, w.Code)
		require.Contains(t, w.Body.String(), code)
	}
}

func (r *resourceStub) Namespaces(id uuid.UUID) ([]string, error) {
	r.calls++
	require.Equal(r.t, httpTeamID, id)
	return []string{"dev"}, r.err
}

func (r *resourceStub) IngressClasses(_ context.Context, id uuid.UUID, ns string) ([]string, error) {
	r.calls++
	require.Equal(r.t, httpTeamID, id)
	require.Equal(r.t, "dev", ns)
	return []string{"traefik"}, r.err
}

func (r *resourceStub) ManifestYAML(_ context.Context, id uuid.UUID, ns, kind, name string, uid uuid.UUID) (string, error) {
	r.calls++
	require.Equal(r.t, httpTeamID, id)
	require.Equal(r.t, "dev", ns)
	if uid != r.uid {
		return "", resources.ErrChanged
	}
	if r.afterRead != nil {
		r.afterRead()
	}
	label := map[string]string{"pods": "Pod", "configmaps": "ConfigMap", "secrets": "Secret"}[kind]
	return "kind: " + label + "\nmetadata:\n  name: " + name + "\n", r.err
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
	require.Contains(r.t, []string{"secrets", "configmaps"}, kind)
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
	}, {
		UID: uuid.New(), Object: resources.EventObject{Kind: "configmaps", Name: "private-config", UID: uuid.New()},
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

func (r *resourceStub) Diagnose(_ context.Context, _ uuid.UUID, ns, kind, name string, uid uuid.UUID, action string, opts resources.LogOptions) (resources.Diagnostic, error) {
	r.calls++
	if opts.Stream != nil {
		if err := opts.Stream(&resources.DiagnosticLog{Logs: "first\ndata: bad"}); err != nil {
			return resources.Diagnostic{}, err
		}
		r.afterRead()
		return resources.Diagnostic{}, opts.Stream(&resources.DiagnosticLog{Logs: "forbidden"})
	}
	if r.afterRead != nil {
		r.afterRead()
	}
	return resources.Diagnostic{DiagnosticLog: &resources.DiagnosticLog{Logs: "hidden-output"}}, r.err
}

func TestLogStreamRechecksBeforeEveryFrame(t *testing.T) {
	for _, fail := range []bool{false, true} {
		stub := &resourceStub{t: t, uid: uuid.New()}
		if fail {
			stub.finishErr = errors.New("audit failed")
		}
		r := newTestRouter(t, fixture{configure: func(reader *fakeReader, d *httpapi.Dependencies) {
			d.Resources, d.ResourceStore = stub, stub
			stub.afterRead = func() { reader.membershipErr = team.ErrAccessDenied }
		}})
		path := "/v1/teams/" + httpTeamID.String() + "/resources/namespaces/dev/pods/test/" + stub.uid.String() + "/logs/demo"
		w := performRequest(r, "GET", path, "Bearer valid-token", map[string][]string{"X-Active-Team-Id": {httpTeamID.String()}, "Accept": {"text/event-stream"}})
		require.Equal(t, []bool{true}, stub.finished)
		require.NotContains(t, w.Body.String(), "forbidden")
		if fail {
			require.Equal(t, 503, w.Code)
			require.NotContains(t, w.Body.String(), "first")
		} else {
			require.Equal(t, 200, w.Code)
			require.Equal(t, "text/event-stream", w.Header().Get("Content-Type"))
			require.Equal(t, "data: {\"logs\":\"first\\ndata: bad\",\"truncated\":false}\n\ndata: {\"error\":403}\n\n", w.Body.String())
		}
	}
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
		{"previous", team.RoleDeveloper, nil, nil, nil, false, 200, 1, []bool{true}},
		{"unavailable previous", team.RoleDeveloper, nil, resources.ErrPreviousLog, nil, false, 404, 1, []bool{false}},
		{"viewer", team.RoleViewer, nil, nil, nil, false, 200, 1, []bool{true}},
		{"release", team.RoleRelease, nil, nil, nil, false, 200, 1, []bool{true}},
		{"begin", team.RoleRelease, failure, nil, nil, false, 503, 0, nil},
		{"finish", team.RoleAdmin, nil, nil, failure, false, 503, 1, []bool{true}},
		{"revoked", team.RoleAdmin, nil, nil, nil, true, 403, 1, []bool{false}},
		{"log rbac", team.RoleAdmin, nil, resources.ErrLogRBAC, nil, false, 403, 1, []bool{false}},
		{"other rbac", team.RoleAdmin, nil, resources.ErrRBAC, nil, false, 403, 1, []bool{false}},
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
			if strings.Contains(tc.label, "previous") {
				path += "?previous=true&sinceSeconds=3600&tailLines=500"
			}
			w := performRequest(r, "GET", path, "Bearer valid-token", map[string][]string{"X-Active-Team-Id": {httpTeamID.String()}})
			require.Equal(t, tc.status, w.Code)
			require.Equal(t, tc.calls, stub.calls)
			require.Equal(t, tc.finished, stub.finished)
			require.NotContains(t, w.Body.String(), "private-failure")
			switch tc.read {
			case resources.ErrLogRBAC:
				require.Contains(t, w.Body.String(), "get pods/log")
			case resources.ErrRBAC:
				require.NotContains(t, w.Body.String(), "get pods/log")
			}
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
	for _, invalid := range []string{"watch=true", "follow=true", "container=app", "tailLines=-1", "tailLines=200&tailLines=500", "sinceSeconds=0", "previous=1", "limitBytes=999999", "sinceSeconds=%zz"} {
		get("pods/x/"+uid+"/logs/demo?"+invalid, 400)
	}
	get("pods/x/"+uid+"/events/demo", 400)
	get("pods/x/bad/metrics", 400)
	get("pods/x/"+uid+"/exec", 400)
	stub.err = resources.ErrMetricsUnavailable
	require.Contains(t, get("pods/x/"+uid+"/metrics", 503), "RESOURCE_METRICS_UNAVAILABLE")
}

func (r *resourceStub) Configuration(_ context.Context, id uuid.UUID, ns, kind, name string, uid uuid.UUID) (resources.Configuration, error) {
	r.calls++
	if uid != r.uid {
		return resources.Configuration{}, resources.ErrChanged
	}
	return resources.Configuration{Version: "1", Data: map[string]string{"private-secret": "[redacted]"}}, nil
}

func (r *resourceStub) Panorama(_ context.Context, id uuid.UUID, ns string, access resources.ConfigurationAccess) (resources.Panorama, error) {
	require.Equal(r.t, httpTeamID, id)
	require.Equal(r.t, "dev", ns)
	p := resources.Panorama{}
	for kind, visible := range map[string]bool{"secrets": access.Secrets, "configmaps": access.ConfigMaps} {
		if visible {
			p.Items = append(p.Items, resources.PanoramaNode{TopologyNode: resources.TopologyNode{Kind: kind}})
		}
	}
	return p, nil
}

func TestResourceConfigurationRoles(t *testing.T) {
	for _, role := range []team.Role{team.RoleViewer, team.RoleDeveloper, team.RoleRelease, team.RoleAdmin} {
		t.Run(string(role), func(t *testing.T) {
			stub := &resourceStub{t: t, uid: uuid.New()}
			r := newTestRouter(t, fixture{configure: func(reader *fakeReader, d *httpapi.Dependencies) {
				reader.membership.Membership.Role = role
				d.Resources = stub
			}})
			path := "/v1/teams/" + httpTeamID.String() + "/resources/namespaces/dev/"
			classes := performRequest(r, "GET", path+"ingressclasses", "Bearer valid-token", map[string][]string{"X-Active-Team-Id": {httpTeamID.String()}})
			if role == team.RoleAdmin || role == team.RoleDeveloper {
				require.Equal(t, 200, classes.Code)
				require.Contains(t, classes.Body.String(), "traefik")
			} else {
				require.Equal(t, 403, classes.Code)
				require.Zero(t, stub.calls)
			}
			w := performRequest(r, "GET", path+"panorama", "Bearer valid-token", map[string][]string{"X-Active-Team-Id": {httpTeamID.String()}})
			require.Equal(t, 200, w.Code)
			for _, kind := range []string{"configmaps", "secrets"} {
				allowed := role != team.RoleViewer && (kind != "secrets" || role != team.RoleRelease)
				require.Equal(t, allowed, strings.Contains(w.Body.String(), kind))
				for _, suffix := range []string{"", "/private-secret/" + stub.uid.String() + "/yaml", "/private-secret/" + stub.uid.String() + "/details"} {
					before := stub.calls
					w := performRequest(r, "GET", path+kind+suffix, "Bearer valid-token", map[string][]string{"X-Active-Team-Id": {httpTeamID.String()}})
					if !allowed {
						require.Equal(t, 403, w.Code)
						require.Equal(t, before, stub.calls)
						require.NotContains(t, w.Body.String(), "private-secret")
					} else {
						require.Equal(t, 200, w.Code)
						require.Contains(t, w.Body.String(), "private-secret")
					}
				}
			}
		})
	}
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
	stub.err = resources.ErrRBAC
	require.Contains(t, get(403), "RESOURCE_READER_DENIED")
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
			items := data["items"].([]any)
			if role == team.RoleViewer {
				require.Len(t, items, 1)
				require.NotContains(t, w.Body.String(), "private-config")
			} else {
				require.Len(t, items, 2)
			}
			require.Equal(t, map[string]any{
				"uid": stub.uid.String(), "at": "2026-01-01T00:00:00Z", "type": "Warning", "reason": "BackOff", "count": float64(2),
				"object": map[string]any{"kind": "pods", "name": "private-pod", "uid": httpMemberID.String()},
			}, items[0])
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
	revoked        bool
	protectedUntil *time.Time
}

func (s *resourceSessions) FindBrowserSession(context.Context, [32]byte, time.Time) (account.Session, error) {
	if s.revoked {
		return account.Session{}, account.ErrInvalidSession
	}
	return account.Session{UserID: httpUserID, ExpiresAt: httpNow.Add(time.Hour), ProtectedUntil: s.protectedUntil}, nil
}

func TestProtectedAdminResourceReads(t *testing.T) {
	until := httpNow.Add(time.Hour)
	sessions := &resourceSessions{protectedUntil: &until}
	stub := &resourceStub{t: t, uid: uuid.New()}
	r := newTestRouter(t, fixture{configure: func(reader *fakeReader, d *httpapi.Dependencies) {
		reader.membership.Membership.Role = team.RoleAdmin
		d.Accounts = &account.Service{Store: sessions, Clock: testkit.FixedClock{Time: httpNow}}
		d.Resources, d.ResourceStore = stub, stub
	}})
	path := "/v1/teams/" + httpTeamID.String() + "/resources/namespaces/dev/"
	headers := map[string][]string{
		"Cookie": {"rock_session=" + base64.RawURLEncoding.EncodeToString(make([]byte, 32))}, "X-Active-Team-Id": {httpTeamID.String()},
	}
	for _, kind := range []string{"secrets", "configmaps"} {
		for _, suffix := range []string{"", "/test/" + stub.uid.String() + "/details", "/test/" + stub.uid.String() + "/yaml"} {
			require.Equal(t, 403, performRequest(r, "GET", path+kind+suffix, "", headers).Code)
		}
	}
	require.Zero(t, stub.calls)
	graph := performRequest(r, "GET", path+"panorama", "", headers)
	require.Equal(t, 200, graph.Code)
	require.NotContains(t, graph.Body.String(), "secrets")
	require.NotContains(t, graph.Body.String(), "configmaps")
	require.Equal(t, 200, performRequest(r, "GET", path+"pods/test/"+stub.uid.String()+"/logs/demo", "", headers).Code)
	require.Equal(t, []bool{true}, stub.finished)
	sessions.protectedUntil = nil
	require.Equal(t, 200, performRequest(r, "GET", path+"secrets", "", headers).Code)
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
