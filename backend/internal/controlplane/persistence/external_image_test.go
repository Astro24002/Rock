package persistence

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/opencontainers/go-digest"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/team"
)

func externalImageStore(t *testing.T, endpoint string) (*ProjectCIStore, uuid.UUID) {
	t.Helper()
	return externalImageStoreWithDB(t, newTestDB(t), endpoint)
}

func externalImageStoreWithDB(t *testing.T, db *gorm.DB, endpoint string) (*ProjectCIStore, uuid.UUID) {
	t.Helper()
	vault, err := credential.NewVault(credential.Keyring{ActiveKeyID: "test", Keys: map[string][]byte{"test": bytes.Repeat([]byte{1}, 32)}, IdempotencyKey: bytes.Repeat([]byte{2}, 32)})
	require.NoError(t, err)
	s := NewProjectCIStore(NewRepository(db), vault)
	g := seedTeam(t, s.db, "engineering", team.TeamStatusActive)
	require.NoError(t, s.db.Model(&g).Update("name", "ADCP").Error)
	r := projectci.TeamRegistry{TeamID: g.ID, RegistryKey: "internal", Category: "image", Endpoint: endpoint, Namespace: "adcp/apps", Username: "reader"}
	require.NoError(t, s.SaveTeamRegistry(t.Context(), r, r.RegistryKey, "private-password"))
	return s, uuid.MustParse(g.ID)
}

func TestExternalImageManifest(t *testing.T) {
	manifest := fmt.Sprintf(`{"schemaVersion":2,"config":{"mediaType":"application/vnd.oci.image.config.v1+json","size":2,"digest":%q},"layers":[]}`, digest.FromString("{}"))
	pin := digest.FromString(manifest).String()
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		u, p, ok := r.BasicAuth()
		if !ok || u != "reader" || p != "private-password" || r.Method != http.MethodGet {
			t.Error("expected authenticated manifest GET")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
		w.Header().Set("Docker-Content-Digest", pin)
		switch r.RequestURI {
		case "/v2/adcp/apps/api/manifests/" + pin, "/v2/adcp/apps/init/manifests/" + pin:
			fmt.Fprint(w, manifest)
		case "/v2/adcp/apps/tampered/manifests/" + pin:
			fmt.Fprint(w, manifest+" ") // Same JSON and digest header, different bytes.
		case "/v2/adcp/apps/redirect/manifests/" + pin:
			http.Redirect(w, r, "/v2/adcp/apps/api/manifests/"+pin, http.StatusFound)
		case "/v2/adcp/apps/denied/manifests/" + pin:
			http.Error(w, "private-response", http.StatusUnauthorized)
		default:
			t.Error("unexpected registry path")
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	s, tid := externalImageStore(t, server.URL)
	prefix := strings.TrimPrefix(server.URL, "https://") + "/adcp/apps/"
	image := func(name string) string { return prefix + name + "@" + pin }
	verify := func(images ...string) ([]ExternalImage, error) {
		return s.verifyExternalImagesWithTransport(t.Context(), tid, images, server.Client().Transport)
	}
	refs := []string{image("init"), image("api"), image("api")}
	got, err := verify(refs...)
	require.NoError(t, err)
	require.Equal(t, int32(2), calls.Load())
	require.Len(t, got, len(refs))
	for i, item := range got {
		data, err := json.Marshal(item)
		require.NoError(t, err)
		require.JSONEq(t, fmt.Sprintf(`{"image":%q,"registry_key":"internal","registry_version":1}`, refs[i]), string(data))
	}
	require.NoError(t, s.db.Transaction(func(tx *gorm.DB) error { return lockExternalImages(tx, tid, got) }))
	require.Equal(t, int32(2), calls.Load())
	for _, name := range []string{"tampered", "redirect", "denied"} {
		before := calls.Load()
		result, err := verify(image("api"), image(name))
		require.Nil(t, result)
		require.Equal(t, delivery.ErrConflict, err)
		require.Equal(t, before+2, calls.Load())
	}
	before := calls.Load()
	_, err = verify(image("api"), image("api:latest"))
	require.ErrorIs(t, err, delivery.ErrInvalid)
	require.NoError(t, s.db.Model(&teamRegistryRow{}).Where("team_id=?", tid).Update("ciphertext", []byte("broken")).Error)
	_, err = verify(image("api"))
	require.ErrorIs(t, err, delivery.ErrConflict)
	require.Equal(t, before, calls.Load())
	for _, model := range []any{&projectCIRunRow{}, &artifactRow{}, &artifactOriginRow{}, &outboxRow{}} {
		var count int64
		require.NoError(t, s.db.Model(model).Count(&count).Error)
		require.Zero(t, count)
	}
}

func TestExternalImageReferences(t *testing.T) {
	const host = "registry.example:5000"
	s, tid := externalImageStore(t, "https://"+host)
	name := host + "/adcp/apps/api"
	pin := "@" + digest.FromString("test").String()
	for _, refs := range [][]string{
		nil, make([]string, 33), {""}, {name}, {name + ":latest"}, {name + ":tag" + pin},
		{name + "@sha256:123"}, {name + "@sha512:" + strings.Repeat("a", 128)},
		{"adcp/apps/api" + pin}, {"registry/adcp/apps/api" + pin}, {"https://" + name + pin},
		{"user:password@" + name + pin}, {name + pin + "\n"}, {name + "/../api" + pin},
	} {
		got, err := s.verifyExternalImages(t.Context(), tid, refs)
		require.ErrorIs(t, err, delivery.ErrInvalid)
		require.Nil(t, got)
	}
	for _, ref := range []string{"registry.example/adcp/apps/api", "evil.example/adcp/apps/api", host + "/engineering/apps/api", host + "/adcp/apps2/api", host + "/adcp/apps"} {
		_, err := s.verifyExternalImages(t.Context(), tid, []string{ref + pin})
		require.ErrorIs(t, err, delivery.ErrConflict)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := s.verifyExternalImages(ctx, tid, []string{name + pin})
	require.ErrorIs(t, err, context.Canceled)
}

func TestExternalImageCommitTrust(t *testing.T) {
	s, tid := externalImageStore(t, "https://registry.example")
	image := ExternalImage{Image: "registry.example/adcp/apps/api@" + digest.FromString("test").String(), RegistryKey: "internal", RegistryVersion: 1}
	lock := func(id uuid.UUID, images ...ExternalImage) error {
		return s.db.Transaction(func(tx *gorm.DB) error { return lockExternalImages(tx, id, images) })
	}
	// SQLite ignores locking clauses. Check the production dialect separately.
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: s.db.ConnPool, SkipInitializeWithVersion: true}), &gorm.Config{DryRun: true, DisableAutomaticPing: true})
	require.NoError(t, err)
	dry := db.Session(&gorm.Session{Initialized: true})
	require.ErrorIs(t, lockExternalImages(dry, tid, []ExternalImage{image}), delivery.ErrConflict)
	require.Contains(t, dry.Statement.SQL.String(), "FOR UPDATE")

	require.NoError(t, lock(tid, image))
	require.ErrorIs(t, lock(tid), delivery.ErrInvalid)
	foreign := seedTeam(t, s.db, "other", team.TeamStatusActive)
	require.NoError(t, s.db.Model(&foreign).Update("name", "ADCP").Error)
	require.ErrorIs(t, lock(uuid.MustParse(foreign.ID), image), delivery.ErrConflict)
	changed := image
	changed.RegistryVersion++
	require.ErrorIs(t, lock(tid, image, changed), delivery.ErrConflict)
	changed = image
	changed.RegistryKey = "other"
	require.ErrorIs(t, lock(tid, changed), delivery.ErrConflict)
	for _, tc := range []struct {
		column string
		value  any
	}{
		{"version", 2}, {"category", "other"}, {"registry_key", "renamed"}, {"endpoint", "http://registry.example"}, {"namespace", "adcp/other"},
	} {
		t.Run(tc.column, func(t *testing.T) {
			tx := s.db.Begin()
			defer tx.Rollback()
			require.NoError(t, tx.Model(&teamRegistryRow{}).Where("team_id=?", tid).Update(tc.column, tc.value).Error)
			require.ErrorIs(t, lockExternalImages(tx, tid, []ExternalImage{image}), delivery.ErrConflict)
		})
	}
	other := teamRegistryRow{TeamRegistry: projectci.TeamRegistry{TeamID: tid.String(), RegistryKey: "another", Endpoint: "https://registry.example", Version: 1, Category: "image"}}
	require.NoError(t, s.db.Create(&other).Error)
	require.ErrorIs(t, lock(tid, image), delivery.ErrConflict)
	require.NoError(t, s.db.Delete(&other).Error)
	require.NoError(t, lock(tid, image))
	require.NoError(t, s.db.Model(&teamRow{}).Where("id=?", tid).Update("name", "newteam").Error)
	require.ErrorIs(t, lock(tid, image), delivery.ErrConflict)
}
