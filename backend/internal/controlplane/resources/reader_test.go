package resources

import (
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	teamID     = "1f8586a2-d541-4ab2-a22e-5aabd468ea6c"
	otherID    = "a50cb05c-5e0d-44d8-91ea-9046c52d0c99"
	nsUID      = "a7420655-d400-40a2-8317-1d20e3581a71"
	podUID     = "851d57c3-34d1-44eb-8949-de727eae847c"
	grantJSON  = `{"team_id":"` + teamID + `","namespace":"dev","uid":"` + nsUID + `"}`
	policyJSON = `[` + grantJSON + `]`
	nsPath     = "/api/v1/namespaces/dev"
	podsPath   = nsPath + "/pods"
	activeNS   = `{"metadata":{"name":"dev","uid":"` + nsUID + `"},"status":{"phase":"Active"}}`
	podItems   = `[{"metadata":{"namespace":"dev","name":"api","uid":"` + podUID + `"}}]`
	podPage    = `{"items":` + podItems + `}`
)

var testTeam = uuid.MustParse(teamID)

func TestNamespaceDiscovery(t *testing.T) {
	r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
		assert.Equal(t, "Bearer reader-only", req.Header.Get("Authorization"))
		switch req.RequestURI {
		case "/api/v1/namespaces?limit=100":
			io.WriteString(w, `{"items":[`+activeNS+`],"metadata":{"continue":"a+b"}}`)
		case "/api/v1/namespaces?limit=100&continue=a%2Bb":
			io.WriteString(w, `{"items":[`+strings.NewReplacer("Active", "Terminating", "dev", "retiring").Replace(activeNS)+`]}`)
		case nsPath:
			io.WriteString(w, activeNS)
		default:
			w.WriteHeader(403)
		}
	})
	writeFixture(t, filepath.Join(r.serviceAccount, "namespace"), "rock")
	for _, name := range []string{"", "dev"} {
		rows, err := r.DiscoverNamespaces(t.Context(), name)
		require.NoError(t, err)
		want := []Namespace{{Name: "dev", UID: uuid.MustParse(nsUID)}}
		if name == "" {
			want = append(want, Namespace{Name: "retiring", UID: uuid.MustParse(nsUID), Protected: true})
		}
		require.Equal(t, want, rows)
	}
	_, err := r.DiscoverNamespaces(t.Context(), "prod")
	require.ErrorIs(t, err, ErrRBAC)
	_, err = r.DiscoverNamespaces(t.Context(), "../secrets")
	require.ErrorIs(t, err, ErrKind)
}

func TestNamespaceDiscoveryWithLocalAdmin(t *testing.T) {
	var localReads atomic.Int32
	r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.RequestURI {
		case "/api/v1/namespaces?limit=100", "/api/v1/namespaces/prod":
			w.WriteHeader(403)
		case nsPath:
			localReads.Add(1)
			io.WriteString(w, activeNS)
		default:
			t.Errorf("unexpected namespace lookup: %s", req.RequestURI)
		}
	})
	path := filepath.Join(r.serviceAccount, "namespace")
	writeFixture(t, path, "../dev")
	_, err := r.DiscoverNamespaces(t.Context(), "")
	require.ErrorIs(t, err, ErrRBAC)
	writeFixture(t, path, "dev\n")
	_, err = r.DiscoverNamespaces(t.Context(), "")
	require.ErrorIs(t, err, ErrRBAC)
	rows, err := r.DiscoverNamespaces(t.Context(), "dev")
	require.NoError(t, err)
	require.Equal(t, []Namespace{{Name: "dev", UID: uuid.MustParse(nsUID), Reserved: true}}, rows)
	_, err = r.DiscoverNamespaces(t.Context(), "prod")
	require.ErrorIs(t, err, ErrRBAC)
	require.EqualValues(t, 1, localReads.Load())
}

func writeFixture(t *testing.T, path, data string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(data), 0600))
}

func testReader(t *testing.T, handler http.HandlerFunc) *Reader {
	t.Helper()
	return testAPIReader(t, func(w http.ResponseWriter, req *http.Request) {
		assert.Equal(t, http.MethodGet, req.Method)
		accept := "application/json"
		if strings.HasSuffix(req.URL.Path, "/secrets") || strings.HasSuffix(req.URL.Path, "/configmaps") || strings.HasSuffix(req.URL.Path, "/ingressclasses") {
			accept = "application/json;as=PartialObjectMetadataList;g=meta.k8s.io;v=v1"
		}
		if req.URL.Query().Get("includeObject") == "Object" || (accept == metadataList && strings.HasPrefix(req.Header.Get("Accept"), tableAccept)) {
			accept = tableAccept + "," + accept
		}
		assert.Equal(t, accept, req.Header.Get("Accept"))
		handler(w, req)
	})
}

func testAPIReader(t *testing.T, handler http.HandlerFunc) *Reader {
	t.Helper()
	dir := t.TempDir()
	r := New(filepath.Join(dir, "grants.json"))
	r.serviceAccount = dir
	writeFixture(t, r.policy, policyJSON)
	writeFixture(t, filepath.Join(dir, "token"), "reader-only\n")
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		handler(w, req)
	}))
	t.Cleanup(s.Close)
	r.endpoint = s.URL
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})
	writeFixture(t, filepath.Join(dir, "ca.crt"), string(ca))
	return r
}

func noRequests(t *testing.T) *Reader {
	t.Helper()
	return testReader(t, func(_ http.ResponseWriter, req *http.Request) {
		t.Errorf("unexpected Kubernetes request: %s", req.URL)
	})
}

func TestTeamScopeAndKindAllowlist(t *testing.T) {
	r := noRequests(t)
	other := uuid.MustParse(otherID)
	prod := strings.NewReplacer(teamID, otherID, "dev", "prod", nsUID, uuid.NewString()).Replace(grantJSON)
	build := strings.NewReplacer("dev", "build", nsUID, uuid.NewString()).Replace(grantJSON)
	writeFixture(t, r.policy, `[`+grantJSON+`,`+prod+`,`+build+`]`)
	names, err := r.Namespaces(testTeam)
	require.NoError(t, err)
	require.Equal(t, []string{"build", "dev"}, names)
	names, err = r.Namespaces(other)
	require.NoError(t, err)
	require.Equal(t, []string{"prod"}, names)
	names, err = r.Namespaces(uuid.New())
	require.NoError(t, err)
	require.Equal(t, []string{}, names)

	for _, ns := range []string{"prod", "", "unknown", "dev/../prod"} {
		items, err := r.List(t.Context(), testTeam, ns, "pods")
		require.ErrorIs(t, err, ErrDenied, ns)
		require.Nil(t, items)
	}
	for _, kind := range []string{"", "secrets", "pods/log", "pods?watch=true", "../pods", "Pods"} {
		items, err := r.List(t.Context(), testTeam, "dev", kind)
		require.ErrorIs(t, err, ErrKind, kind)
		require.Nil(t, items)
	}
}

func TestUnconfiguredReaderHasNoGrants(t *testing.T) {
	r := New("")
	names, err := r.Namespaces(testTeam)
	require.NoError(t, err)
	require.Equal(t, []string{}, names)
	_, err = r.List(t.Context(), testTeam, "default", "pods")
	require.ErrorIs(t, err, ErrDenied)
}

func TestInvalidPolicyFailsClosed(t *testing.T) {
	r := noRequests(t)
	other := strings.Replace(grantJSON, teamID, otherID, 1)
	for _, tc := range []struct{ name, policy string }{
		{"missing", ""},
		{"null", `null`},
		{"malformed", `[{`},
		{"trailing", policyJSON + ` []`},
		{"unknown field", strings.Replace(policyJSON, `{`, `{"admin":true,`, 1)},
		{"zero team", strings.Replace(policyJSON, teamID, uuid.Nil.String(), 1)},
		{"zero uid", strings.Replace(policyJSON, nsUID, uuid.Nil.String(), 1)},
		{"invalid uid", strings.Replace(policyJSON, nsUID, "bad", 1)},
		{"invalid namespace", strings.Replace(policyJSON, "dev", "Dev/test", 1)},
		{"long namespace", strings.Replace(policyJSON, "dev", strings.Repeat("a", 64), 1)},
		{"duplicate", `[` + grantJSON + `,` + grantJSON + `]`},
		{"shared namespace", `[` + grantJSON + `,` + other + `]`},
		{"invalid other team grant", `[` + grantJSON + `,` + strings.Replace(other, "dev", "-prod", 1) + `]`},
		{"oversize", policyJSON + strings.Repeat(" ", 1<<20)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.policy == "" {
				require.NoError(t, os.Remove(r.policy))
			} else {
				writeFixture(t, r.policy, tc.policy)
			}
			names, err := r.Namespaces(testTeam)
			require.ErrorIs(t, err, ErrUnavailable)
			require.Nil(t, names)
			items, err := r.List(t.Context(), testTeam, "dev", "pods")
			require.ErrorIs(t, err, ErrUnavailable)
			require.Nil(t, items)
		})
	}
}

func TestNamespaceIdentityBeforeAndAfterList(t *testing.T) {
	replaced := strings.Replace(activeNS, nsUID, uuid.NewString(), 1)
	for _, tc := range []struct {
		name, namespace string
		afterList       bool
	}{
		{"replaced before", replaced, false},
		{"replaced during", replaced, true},
		{"wrong name", strings.Replace(activeNS, "dev", "prod", 1), false},
		{"inactive", strings.Replace(activeNS, "Active", "Terminating", 1), false},
		{"deleting", strings.Replace(activeNS, `"name"`, `"deletionTimestamp":"2026-01-01T00:00:00Z","name"`, 1), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var listed atomic.Bool
			r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
				switch req.URL.Path {
				case nsPath:
					if tc.afterList && !listed.Load() {
						io.WriteString(w, activeNS)
					} else {
						io.WriteString(w, tc.namespace)
					}
				case podsPath:
					listed.Store(true)
					io.WriteString(w, podPage)
				default:
					t.Errorf("unexpected request %s", req.URL)
				}
			})
			items, err := r.List(t.Context(), testTeam, "dev", "pods")
			require.ErrorIs(t, err, ErrChanged)
			require.Nil(t, items)
			require.Equal(t, tc.afterList, listed.Load())
		})
	}
}

func TestRecheckPolicyBeforeReturningItems(t *testing.T) {
	for _, tc := range []struct {
		name, policy string
		want         error
	}{
		{"revoked", `[]`, ErrDenied},
		{"reassigned", strings.Replace(policyJSON, teamID, otherID, 1), ErrDenied},
		{"uid changed", strings.Replace(policyJSON, nsUID, uuid.NewString(), 1), ErrDenied},
		{"invalid", `null`, ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			r := testReader(t, mux.ServeHTTP)
			writeFixture(t, r.policy+".new", tc.policy)
			mux.HandleFunc(nsPath, func(w http.ResponseWriter, _ *http.Request) {
				io.WriteString(w, activeNS)
			})
			mux.HandleFunc(podsPath, func(w http.ResponseWriter, _ *http.Request) {
				assert.NoError(t, os.Rename(r.policy+".new", r.policy))
				io.WriteString(w, podPage)
			})
			items, err := r.List(t.Context(), testTeam, "dev", "pods")
			require.ErrorIs(t, err, tc.want)
			require.Nil(t, items)
		})
	}
}

func TestSecondPageFailureDiscardsItems(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
		body string
		want error
	}{
		{"redirect", 307, "private-message", ErrUnavailable},
		{"unauthorized", 401, "private-message", ErrRBAC},
		{"forbidden", 403, "private-message", ErrRBAC},
		{"not found", 404, "private-message", ErrChanged},
		{"expired", 410, "private-message", ErrChanged},
		{"unavailable", 503, "private-message", ErrUnavailable},
		{"malformed", 200, `{"private-message":`, ErrUnavailable},
		{"missing items", 200, `{}`, ErrUnavailable},
		{"foreign item", 200, strings.Replace(podPage, "dev", "prod", 1), ErrUnavailable},
		{"missing name", 200, strings.Replace(podPage, "api", "", 1), ErrUnavailable},
		{"nil uid", 200, strings.Replace(podPage, podUID, uuid.Nil.String(), 1), ErrUnavailable},
		{"oversize", 200, podPage + strings.Repeat(" ", 8<<20), ErrLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
				switch req.URL.Path {
				case nsPath:
					io.WriteString(w, activeNS)
				case podsPath:
					if req.URL.Query().Get("continue") == "" {
						io.WriteString(w, `{"metadata":{"continue":"next"},"items":`+podItems+`}`)
						return
					}
					if tc.code == http.StatusTemporaryRedirect {
						w.Header().Set("Location", "/unexpected")
					}
					w.WriteHeader(tc.code)
					io.WriteString(w, tc.body)
				default:
					t.Errorf("followed unexpected URL %s", req.URL)
				}
			})
			items, err := r.List(t.Context(), testTeam, "dev", "pods")
			require.ErrorIs(t, err, tc.want)
			require.Nil(t, items)
			require.NotContains(t, err.Error(), "private-message")
			require.NotContains(t, err.Error(), "reader-only")
		})
	}
}

func TestPageLimit(t *testing.T) {
	var pages atomic.Int32
	r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == nsPath {
			io.WriteString(w, activeNS)
			return
		}
		if pages.Add(1) > 25 {
			t.Error("exceeded page limit")
			return
		}
		io.WriteString(w, `{"metadata":{"continue":"next"},"items":[]}`)
	})
	items, err := r.List(t.Context(), testTeam, "dev", "pods")
	require.ErrorIs(t, err, ErrLimit)
	require.Nil(t, items)
	require.EqualValues(t, 25, pages.Load())
}

func TestPaginationAndReaderCredentialRotation(t *testing.T) {
	const cursor = "a+/=&limit=999#x"
	var calls atomic.Int32
	r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
		n := calls.Add(1)
		if n <= 4 {
			assert.Equal(t, "Bearer reader-only", req.Header.Get("Authorization"))
		} else {
			assert.Equal(t, "Bearer rotated", req.Header.Get("Authorization"))
		}
		switch n {
		case 1, 4, 5, 7:
			assert.Equal(t, nsPath, req.RequestURI)
			io.WriteString(w, activeNS)
		case 2:
			assert.Equal(t, podsPath+"?limit=100&includeObject=Object", req.RequestURI)
			io.WriteString(w, `{"metadata":{"continue":"`+cursor+`"},"items":`+podItems+`}`)
		case 3:
			assert.Equal(t, podsPath, req.URL.Path)
			assert.Equal(t, url.Values{"limit": {"100"}, "includeObject": {"Object"}, "continue": {cursor}}, req.URL.Query())
			io.WriteString(w, strings.NewReplacer("api", "worker", podUID, uuid.NewString()).Replace(podPage))
		case 6:
			assert.Equal(t, podsPath+"?limit=100&includeObject=Object", req.RequestURI)
			io.WriteString(w, `{"items":[]}`)
		default:
			t.Errorf("unexpected request %s", req.URL)
		}
	})
	platformToken := filepath.Join(t.TempDir(), "platform-token")
	writeFixture(t, platformToken, "platform-credential")
	t.Setenv("ROCK_K8S_TOKEN_FILE", platformToken)
	t.Setenv("ROCK_K8S_API_URL", r.endpoint)
	t.Setenv("ROCK_K8S_CA_FILE", filepath.Join(r.serviceAccount, "ca.crt"))
	items, err := r.List(t.Context(), testTeam, "dev", "pods")
	require.NoError(t, err)
	require.Len(t, items, 2)
	require.Equal(t, "api", items[0].Name)
	require.Equal(t, "worker", items[1].Name)
	require.EqualValues(t, 4, calls.Load())

	token := filepath.Join(r.serviceAccount, "token")
	writeFixture(t, token+".new", "rotated\n")
	require.NoError(t, os.Rename(token+".new", token))
	items, err = r.List(t.Context(), testTeam, "dev", "pods")
	require.NoError(t, err)
	require.Equal(t, []Workload{}, items)
	require.NoError(t, os.Remove(token))
	items, err = r.List(t.Context(), testTeam, "dev", "pods")
	require.ErrorIs(t, err, ErrUnavailable)
	require.Nil(t, items)
	writeFixture(t, token, " \n")
	items, err = r.List(t.Context(), testTeam, "dev", "pods")
	require.ErrorIs(t, err, ErrUnavailable)
	require.Nil(t, items)
	writeFixture(t, token, "rotated")
	writeFixture(t, filepath.Join(r.serviceAccount, "ca.crt"), "invalid")
	items, err = r.List(t.Context(), testTeam, "dev", "pods")
	require.ErrorIs(t, err, ErrUnavailable)
	require.Nil(t, items)
	require.EqualValues(t, 7, calls.Load())
}
