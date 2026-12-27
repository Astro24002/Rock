package persistence

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRegistryCategoryIsolation(t *testing.T) {
	ctx := t.Context()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/":
			io.WriteString(w, "{}")
		case "/v2/_catalog":
			io.WriteString(w, `{"repositories":["shared/app"]}`)
		case "/v2/shared/app/tags/list":
			io.WriteString(w, `{"tags":["1.2.3","latest","opaque"]}`)
		case "/v2/shared/app/manifests/latest":
			io.WriteString(w, `{"schemaVersion":2,"config":{"mediaType":"application/vnd.cncf.helm.config.v1+json"}}`)
		case "/v2/shared/app/manifests/1.2.3":
			io.WriteString(w, `{"schemaVersion":2,"config":{"mediaType":"application/vnd.oci.image.config.v1+json"}}`)
		case "/v2/shared/app/manifests/opaque":
			io.WriteString(w, `{"schemaVersion":2,"artifactType":"example/other"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	s, team := externalImageStore(t, "https://unrelated.example")
	var imageKey string
	for _, category := range []string{"image", "helm"} {
		input := RegistryInput{Name: category, Category: category, Endpoint: server.URL}
		info, err := s.SavePlatformRegistry(ctx, "", input)
		require.NoError(t, err)
		require.Equal(t, category, info.Category)
		_, err = s.SavePlatformRegistry(ctx, "", input)
		require.ErrorIs(t, err, ErrOCIConflict)
		if category == "image" {
			imageKey = info.Key
			_, err = s.GrantPlatformRegistry(ctx, imageKey, RegistryGrantInput{TeamID: team, Namespace: "shared"})
			require.NoError(t, err)
		} else {
			require.NotEqual(t, imageKey, info.Key)
			_, err = s.PlatformRegistrySnapshot(ctx, team.String(), info.Key)
			require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		}
		job, err := s.claimRegistrySync(ctx, time.Now().UTC())
		require.NoError(t, err)
		require.NoError(t, s.syncRegistry(ctx, job))
		data, err := s.PlatformRegistrySnapshot(ctx, "", info.Key)
		require.NoError(t, err)
		require.Len(t, data.Items, 1)
		require.Equal(t, []string{map[string]string{"image": "1.2.3", "helm": "latest"}[category]}, data.Items[0].Tags)
	}
}

func TestPlatformSnapshotHarborNamespaceSelection(t *testing.T) {
	ctx := t.Context()
	var full, scoped atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/":
			w.Header().Set("WWW-Authenticate", `Bearer realm="http://`+r.Host+`/token",service="harbor-registry"`)
			w.WriteHeader(401)
		case "/api/v2.0/repositories":
			full.Add(1)
			io.WriteString(w, `[{"name":"test/app"}]`)
		case "/api/v2.0/projects/nano-space/repositories":
			scoped.Add(1)
			io.WriteString(w, `[{"name":"nano-space/sub/api","artifact_count":1},{"name":"nano-space2/other"}]`)
		case "/api/v2.0/projects/adcp-space/repositories":
			scoped.Add(1)
			io.WriteString(w, `[{"name":"adcp-space/api","artifact_count":1}]`)
		case "/api/v2.0/projects/nano-space/repositories/sub%2Fapi/artifacts", "/api/v2.0/projects/adcp-space/repositories/api/artifacts":
			io.WriteString(w, `[{"type":"IMAGE","tags":[{"name":"v1"}]}]`)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	s, _ := externalImageStore(t, "https://unrelated.example")
	in := RegistryInput{Endpoint: srv.URL, Name: "Hub"}
	for _, bad := range []string{"", "alpha/app", "../all", "Team", "*", "h?x=y"} {
		in.SyncNamespaces = []string{bad}
		_, err := s.SavePlatformRegistry(ctx, "hub", in)
		require.ErrorIs(t, err, ErrOCIInvalid)
	}
	in.SyncNamespaces = []string{"nano-space", "adcp-space"}
	_, err := s.SavePlatformRegistry(ctx, "hub", in)
	require.NoError(t, err)
	job, err := s.claimRegistrySync(ctx, time.Now().UTC())
	require.NoError(t, err)
	job.CheckedAt = &job.CreatedAt
	require.NoError(t, s.syncRegistry(ctx, job))
	require.Zero(t, full.Load())
	require.EqualValues(t, 2, scoped.Load())
	out, err := s.PlatformRegistrySnapshot(ctx, "", "hub")
	require.NoError(t, err)
	require.Len(t, out.Items, 2)
	require.Equal(t, "adcp-space/api", out.Items[0].Repository)
	require.Equal(t, "nano-space/sub/api", out.Items[1].Repository)
}

func TestPlatformSnapshotHarbor(t *testing.T) {
	ctx := t.Context()
	var queries atomic.Int32
	var generation atomic.Int32
	var broken, tagsDown atomic.Bool
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/":
			w.Header().Set("WWW-Authenticate", `Bearer realm="http://`+r.Host+`/token",service="harbor-registry"`)
			w.WriteHeader(401)
		case "/api/v2.0/repositories":
			if broken.Load() {
				w.WriteHeader(503)
				return
			}
			w.Header().Set("X-Total-Count", "2")
			switch r.URL.Query().Get("page") {
			case "1":
				fmt.Fprintf(w, `[{"id":1,"name":"app/sub/api","artifact_count":3,"update_time":"rev%d"}]`, generation.Load())
			case "2":
				io.WriteString(w, `[{"id":2,"name":"app/db","artifact_count":1,"update_time":"stable"}]`)
			default:
				t.Error("unexpected page")
				w.WriteHeader(400)
			}
		case "/api/v2.0/projects/app/repositories/sub%2Fapi/artifacts", "/api/v2.0/projects/app/repositories/db/artifacts":
			queries.Add(1)
			if tagsDown.Load() {
				w.WriteHeader(503)
				return
			}
			fmt.Fprintf(w, `[{"type":"IMAGE","tags":[{"name":"v%d"}]},{"type":"CHART","tags":[{"name":"1.2.3"}]}]`, generation.Load())
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer registry.Close()
	s, _ := externalImageStore(t, "https://unrelated.example")
	info, err := s.SavePlatformRegistry(ctx, "demo", RegistryInput{Name: "Hub", Endpoint: registry.URL})
	require.NoError(t, err)
	syncOnce := func() RegistrySnapshot {
		require.NoError(t, s.RequestRegistrySync(ctx, info.Key))
		job, err := s.claimRegistrySync(ctx, time.Now().UTC())
		require.NoError(t, err)
		job.CheckedAt = &info.CreatedAt
		require.NoError(t, s.syncRegistry(ctx, job))
		out, err := s.PlatformRegistrySnapshot(ctx, "", info.Key)
		require.NoError(t, err)
		return out
	}
	require.Len(t, syncOnce().Items, 2)
	require.EqualValues(t, 2, queries.Load())
	require.Empty(t, syncOnce().SyncError)
	require.EqualValues(t, 2, queries.Load())
	generation.Store(1)
	out := syncOnce()
	require.EqualValues(t, 3, queries.Load())
	require.Equal(t, []string{"v1"}, out.Items[1].Tags)
	require.Nil(t, out.Items[1].ArtifactCount)
	generation.Store(2)
	tagsDown.Store(true)
	delayed := syncOnce()
	require.True(t, delayed.Items[1].Pending)
	require.Nil(t, delayed.Items[1].ArtifactCount)
	require.Equal(t, []string{"v1"}, delayed.Items[1].Tags)
	require.False(t, delayed.Items[0].Pending)
	tagsDown.Store(false)
	require.NoError(t, s.fillHarborTags(ctx, platformRegistry{RegistryInfo: info}))
	out, err = s.PlatformRegistrySnapshot(ctx, "", info.Key)
	require.NoError(t, err)
	require.False(t, out.Items[1].Pending)
	require.Equal(t, []string{"v2"}, out.Items[1].Tags)
	broken.Store(true)
	require.Equal(t, out.Items, syncOnce().Items)
}

func TestPlatformSnapshotRefreshAndHealth(t *testing.T) {
	ctx := t.Context()
	var unhealthy, failTags atomic.Bool
	var calls atomic.Int32
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if unhealthy.Load() {
			w.WriteHeader(503)
			return
		}
		switch r.URL.Path {
		case "/v2/":
			io.WriteString(w, "{}")
		case "/v2/_catalog":
			io.WriteString(w, `{"repositories":["dest/app","dest2/app","base"]}`)
		case "/v2/dest/app/tags/list", "/v2/dest2/app/tags/list", "/v2/base/tags/list":
			if failTags.Load() && r.URL.Path == "/v2/base/tags/list" {
				w.WriteHeader(500)
				return
			}
			io.WriteString(w, `{"tags":["v1","v2","chart"]}`)
		case "/v2/dest/app/manifests/chart", "/v2/dest2/app/manifests/chart", "/v2/base/manifests/chart":
			io.WriteString(w, `{"schemaVersion":2,"config":{"mediaType":"application/vnd.cncf.helm.config.v1+json"}}`)
		case "/v2/dest/app/manifests/v1", "/v2/dest2/app/manifests/v1", "/v2/base/manifests/v1", "/v2/dest/app/manifests/v2", "/v2/dest2/app/manifests/v2", "/v2/base/manifests/v2":
			io.WriteString(w, `{"schemaVersion":2,"config":{"mediaType":"application/vnd.oci.image.config.v1+json"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer registry.Close()
	s, tid := externalImageStore(t, "https://unrelated.example")
	info, err := s.SavePlatformRegistry(ctx, "demo", RegistryInput{Name: "Hub", Endpoint: registry.URL})
	require.NoError(t, err)
	g, err := s.GrantPlatformRegistry(ctx, info.Key, RegistryGrantInput{TeamID: tid, Namespace: "dest"})
	require.NoError(t, err)
	read := func(team string) RegistrySnapshot {
		snap, err := s.PlatformRegistrySnapshot(ctx, team, info.Key)
		require.NoError(t, err)
		return snap
	}
	require.True(t, read("").Syncing)
	require.Zero(t, calls.Load())
	claim := func(at time.Time) platformRegistry {
		r, err := s.claimRegistrySync(ctx, at)
		require.NoError(t, err)
		return r
	}
	now := time.Now().UTC().Truncate(time.Second)
	first := claim(now)
	require.Equal(t, info.Key, first.Key)
	require.NoError(t, s.RequestRegistrySync(ctx, info.Key))
	require.Empty(t, claim(now.Add(time.Minute)).Key)
	require.NoError(t, s.syncRegistry(ctx, first))
	n := calls.Load()
	admin := read("")
	require.Len(t, admin.Items, 3)
	require.NotNil(t, admin.SyncedAt)
	require.False(t, admin.Syncing)
	require.Equal(t, []RegistryImage{{Repository: "dest/app", Tags: []string{"v1", "v2"}}}, read(tid.String()).Items)
	require.NoError(t, s.RevokePlatformRegistry(ctx, info.Key, g.ID))
	_, err = s.PlatformRegistrySnapshot(ctx, tid.String(), info.Key)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Equal(t, n, calls.Load(), "browsing must never contact the registry")
	require.Empty(t, claim(now.Add(179*time.Second)).Key)
	require.NoError(t, s.RequestRegistrySync(ctx, info.Key))
	require.True(t, read("").Syncing)
	failTags.Store(true)
	require.NoError(t, s.syncRegistry(ctx, claim(now)))
	failed := read("")
	require.Equal(t, "OCI_READ_FAILED", failed.SyncError)
	require.False(t, failed.Syncing)
	require.Equal(t, admin.SyncedAt, failed.SyncedAt)
	require.Equal(t, admin.Items, failed.Items)
	failTags.Store(false)
	due := claim(now.Add(180 * time.Second))
	require.Equal(t, info.Key, due.Key)
	require.NoError(t, s.syncRegistry(ctx, due))
	require.Empty(t, read("").SyncError)

	unhealthy.Store(true)
	check := func() *time.Time {
		got, err := s.CheckPlatformRegistry(ctx, info.Key)
		require.NoError(t, err)
		return got.UnhealthySince
	}
	since := check()
	require.NotNil(t, since)
	require.Equal(t, since, check())
	unhealthy.Store(false)
	require.Nil(t, check())
	require.NoError(t, s.DeletePlatformRegistry(ctx, info.Key, info.Version))
	var left int64
	require.NoError(t, s.db.Model(&platformRegistryImage{}).Count(&left).Error)
	require.Zero(t, left)
}
