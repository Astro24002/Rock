package persistence

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"rock/internal/controlplane/identity"
	oci "rock/internal/controlplane/platformartifact"
	"rock/internal/controlplane/team"
)

func copyFixture(t *testing.T, db *gorm.DB, endpoint string) (*ProjectCIStore, string, string, oci.NamespaceGrant, CopyInput) {
	t.Helper()
	ctx := t.Context()
	s, tid := externalImageStoreWithDB(t, db, "https://unrelated.example")
	actor := seedUser(t, s.db, identity.UserStatusActive, "dev@example.org")
	seedMembership(t, s.db, actor.ID, tid.String(), team.RoleDeveloper, team.MembershipStatusActive, time.Now().Add(-time.Hour), nil)
	in := RegistryInput{Name: "Shared", Endpoint: endpoint, Username: "robot", Password: "test-password"}
	reg, err := s.SavePlatformRegistry(ctx, "internal", in)
	require.NoError(t, err)
	require.Equal(t, 1, reg.Version)
	_, err = s.GrantPlatformRegistry(ctx, reg.Key, RegistryGrantInput{tid, "src", false})
	require.NoError(t, err)
	dest, err := s.GrantPlatformRegistry(ctx, reg.Key, RegistryGrantInput{tid, "dest", true})
	require.NoError(t, err)
	host := strings.TrimPrefix(endpoint, "https://")
	return s, tid.String(), actor.ID, dest, CopyInput{Source: host + "/src/image:v1", Target: host + "/dest/image:v1"}
}

func TestPlatformRegistryIsolation(t *testing.T) {
	ctx := t.Context()
	s, tid, actor, dest, in := copyFixture(t, newTestDB(t), "https://registry.example")
	list, err := s.PlatformRegistryDirectory(ctx, tid)
	require.NoError(t, err)
	require.Len(t, list.Registries, 1)
	require.Len(t, list.Grants, 2)
	require.Equal(t, "ADCP", list.Grants[0].TeamName)
	require.Empty(t, list.Registries[0].Username)
	admin, err := s.PlatformRegistryDirectory(ctx, "")
	require.NoError(t, err)
	require.Equal(t, "robot", admin.Registries[0].Username)
	raw, _ := json.Marshal(admin)
	require.NotContains(t, string(raw), "test-password")
	own, err := s.ListTeamRegistries(ctx, uuid.MustParse(tid))
	require.NoError(t, err)
	require.Len(t, own, 1)
	require.Equal(t, "https://unrelated.example", own[0].Endpoint)
	other := uuid.NewString()
	empty, err := s.PlatformRegistryDirectory(ctx, other)
	require.NoError(t, err)
	require.Empty(t, empty.Registries)
	require.Empty(t, empty.Grants)
	require.ErrorIs(t, s.DeletePlatformRegistry(ctx, "internal", 1), ErrOCIConflict)
	for _, bad := range []CopyInput{
		{Source: in.Source, Target: "registry.example/dest2/image:v1"},
		{Source: "registry.example/private/api:v2", Target: in.Target},
		{Source: "outside.example/src/api:v2", Target: in.Target},
	} {
		_, err = s.QueuePlatformCopy(ctx, tid, actor, "invalid", "", bad)
		require.ErrorIs(t, err, ErrOCIDenied)
	}
	queued, err := s.QueuePlatformCopy(ctx, tid, actor, "key", "", in)
	require.NoError(t, err)
	require.Equal(t, "queued", queued.Status)
	same, err := s.QueuePlatformCopy(ctx, tid, actor, "key", "", in)
	require.NoError(t, err)
	require.Equal(t, queued.ID, same.ID)
	_, err = s.QueuePlatformCopy(ctx, tid, actor, "duplicate", "", in)
	require.ErrorIs(t, err, ErrOCIConflict)
	_, err = s.PlatformCopy(ctx, other, queued.ID)
	require.Error(t, err)
	require.NoError(t, s.RevokePlatformRegistry(ctx, "internal", dest.ID))
	_, err = s.GrantPlatformRegistry(ctx, "internal", RegistryGrantInput{uuid.MustParse(tid), "dest", true})
	require.NoError(t, err)
	row, err := s.claimCopy(ctx, time.Now().UTC())
	require.NoError(t, err)
	_, err = s.transfer(ctx, row)
	require.ErrorIs(t, err, ErrOCIDenied)
	require.NoError(t, s.finishCopy(ctx, row, oci.CopyResult{}, err))
	retry, err := s.QueuePlatformCopy(ctx, tid, actor, "retry", row.ID, CopyInput{})
	require.NoError(t, err)
	cancelled, err := s.CancelPlatformCopy(ctx, tid, retry.ID)
	require.NoError(t, err)
	require.Equal(t, "cancelled", cancelled.Status)
	_, err = s.QueuePlatformCopy(ctx, tid, actor, "retry2", row.ID, CopyInput{})
	require.NoError(t, err)
	orphan, err := s.claimCopy(ctx, time.Now().UTC().Add(-2*copyLease))
	require.NoError(t, err)
	_, err = s.claimCopy(ctx, time.Now().UTC())
	require.NoError(t, err)
	expired, err := s.PlatformCopy(ctx, tid, orphan.ID)
	require.NoError(t, err)
	require.Equal(t, "INTERRUPTED", expired.ErrorCode)
	list, err = s.PlatformRegistryDirectory(ctx, tid)
	require.NoError(t, err)
	for _, grant := range list.Grants {
		require.NoError(t, s.RevokePlatformRegistry(ctx, "internal", grant.ID))
	}
	require.NoError(t, s.DeletePlatformRegistry(ctx, "internal", 1))
	list, err = s.PlatformRegistryDirectory(ctx, "")
	require.NoError(t, err)
	require.Empty(t, list.Registries)
	require.NotEmpty(t, list.Copies)
}

func TestPlatformCopyAllGrantedNamespaces(t *testing.T) {
	ctx := t.Context()
	s, tid, actor, dest, in := copyFixture(t, newTestDB(t), "https://registry.example")
	teamID := uuid.MustParse(tid)
	require.NoError(t, s.db.Model(&platformGrant{}).Where("team_id=?", tid).Update("writable", false).Error)
	directory, err := s.PlatformRegistryDirectory(ctx, tid)
	require.NoError(t, err)
	require.Len(t, directory.Grants, 2)
	for _, g := range directory.Grants {
		require.True(t, g.Writable)
	}
	in.Target = "registry.example/dest/private/image:v1"
	_, err = s.QueuePlatformCopy(ctx, tid, actor, "before", "", in)
	require.NoError(t, err)
	created, err := s.UpdatePlatformRegistryGrants(ctx, "internal", RegistryGrantChanges{
		TeamID: teamID, Permissions: []RegistryPermission{{Namespace: "dest/private"}, {Namespace: "public", Copy: true}},
	})
	require.NoError(t, err)
	require.True(t, created[0].Writable)
	require.True(t, created[1].Writable)
	row, err := s.claimCopy(ctx, time.Now().UTC())
	require.NoError(t, err)
	_, _, err = row.authorize(ctx, s.db)
	require.NoError(t, err)
	require.Equal(t, dest.ID, row.TargetGrantID)
	_, err = s.QueuePlatformCopy(ctx, tid, actor, "out", "", CopyInput{Source: in.Target, Target: "registry.example/public/image:v1"})
	require.NoError(t, err)

	_, err = s.UpdatePlatformRegistryGrants(ctx, "internal", RegistryGrantChanges{
		TeamID: teamID, RevokeIDs: []uuid.UUID{uuid.MustParse(dest.ID)}, Namespaces: []string{"dest"},
	})
	require.ErrorIs(t, err, ErrOCIConflict)
	require.NoError(t, s.RevokePlatformRegistry(ctx, "internal", dest.ID))
	_, _, err = row.authorize(ctx, s.db)
	require.ErrorIs(t, err, ErrOCIDenied)
	in.Target = "registry.example/dest/image:v2"
	_, err = s.QueuePlatformCopy(ctx, tid, actor, "revoked", "", in)
	require.ErrorIs(t, err, ErrOCIDenied)
	in.Target = "registry.example/dest/private/image:v2"
	_, err = s.QueuePlatformCopy(ctx, tid, actor, "allowed", "", in)
	require.NoError(t, err)
}

func TestPlatformCopyAsyncTLS(t *testing.T) {
	exercisePlatformCopy(t, newTestDB(t))
}

func TestPlatformCopyMariaDB(t *testing.T) {
	dsn := os.Getenv("ROCK_OCI_TEST_DSN")
	if dsn == "" {
		t.Skip("requires a disposable migrated MariaDB schema named rock_oci_test")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	var database string
	require.NoError(t, db.Raw("SELECT DATABASE()").Scan(&database).Error)
	require.Equal(t, "rock_oci_test", database)
	exercisePlatformCopy(t, db)
}

func exercisePlatformCopy(t *testing.T, db *gorm.DB) {
	t.Helper()
	ctx := t.Context()
	store := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
	srv := httptest.NewTLSServer(store)
	defer srv.Close()
	old := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	defer func() { http.DefaultTransport = old }()
	s, tid, actor, _, in := copyFixture(t, db, srv.URL)
	image, err := random.Image(512, 2)
	require.NoError(t, err)
	ref, err := name.ParseReference(in.Source)
	require.NoError(t, err)
	// Use an HTTPS origin for loopback as well.
	reg, err := name.NewRegistry(strings.TrimPrefix(srv.URL, "https://"))
	require.NoError(t, err)
	require.NoError(t, remote.Write(reg.Repo("src/image").Tag(ref.Identifier()), image, remote.WithTransport(srv.Client().Transport)))
	check, err := s.CheckPlatformRegistry(ctx, "internal")
	require.NoError(t, err)
	require.Equal(t, "healthy", check.Health)
	queued, err := s.QueuePlatformCopy(ctx, tid, actor, "enqueue", "", in)
	require.NoError(t, err)
	work, stop := context.WithCancel(ctx)
	defer stop()
	s.RunPlatformCopies(work, func(_ time.Time, err error) { stop(); require.NoError(t, err) })
	completed, err := s.PlatformCopy(ctx, tid, queued.ID)
	require.NoError(t, err)
	require.Equal(t, "succeeded", completed.Status, completed.ErrorCode)
	digest, err := image.Digest()
	require.NoError(t, err)
	require.Equal(t, digest.String(), completed.SourceDigest)
	require.Equal(t, completed.SourceDigest, completed.Digest)
	require.Positive(t, completed.Size)
	directory, err := s.PlatformRegistryDirectory(ctx, tid)
	require.NoError(t, err)
	require.Len(t, directory.Copies, 1)
	require.Equal(t, completed.ID, directory.Copies[0].ID)
	require.Empty(t, directory.Registries[0].Username)
	run, err := s.claimRegistrySync(ctx, time.Now().UTC())
	require.NoError(t, err)
	require.Equal(t, "internal", run.Key)
	require.NoError(t, s.syncRegistry(ctx, run))
	repos, err := s.PlatformRegistryContents(ctx, tid, "internal", "dest", "")
	require.NoError(t, err)
	require.Equal(t, []string{"dest/image"}, repos)
	tags, err := s.PlatformRegistryContents(ctx, tid, "internal", "dest", "dest/image")
	require.NoError(t, err)
	require.Equal(t, []string{"v1"}, tags)
	input := RegistryInput{Name: "Shared", Endpoint: srv.URL, Username: "robot", Version: 1, SyncNamespaces: []string{"dest", " dest ", "aux"}}
	info, err := s.SavePlatformRegistry(ctx, "internal", input)
	require.NoError(t, err)
	require.Equal(t, []string{"aux", "dest"}, info.SyncNamespaces)
	admin, err := s.PlatformRegistryDirectory(ctx, "")
	require.NoError(t, err)
	require.Equal(t, info.SyncNamespaces, admin.Registries[0].SyncNamespaces)
	teamView, err := s.PlatformRegistryDirectory(ctx, tid)
	require.NoError(t, err)
	require.Empty(t, teamView.Registries[0].SyncNamespaces)
	require.Len(t, teamView.Grants, 2)
	snap, err := s.PlatformRegistrySnapshot(ctx, "", "internal")
	require.NoError(t, err)
	require.True(t, snap.Syncing)
	require.Len(t, snap.Items, 1)
	require.Equal(t, "dest/image", snap.Items[0].Repository)
	run, err = s.claimRegistrySync(ctx, time.Now().UTC())
	require.NoError(t, err)
	require.NoError(t, s.syncRegistry(ctx, run))
	snap, err = s.PlatformRegistrySnapshot(ctx, "", "internal")
	require.NoError(t, err)
	require.Len(t, snap.Items, 1)
	input.SyncNamespaces = []string{}
	input.Version = info.Version
	_, err = s.SavePlatformRegistry(ctx, "internal", input)
	require.NoError(t, err)
	run, err = s.claimRegistrySync(ctx, time.Now().UTC())
	require.NoError(t, err)
	require.Empty(t, run.SyncNamespaces)
	require.NoError(t, s.syncRegistry(ctx, run))
	snap, err = s.PlatformRegistrySnapshot(ctx, "", "internal")
	require.NoError(t, err)
	require.Len(t, snap.Items, 2)
}
