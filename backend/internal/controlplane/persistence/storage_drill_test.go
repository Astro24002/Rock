package persistence

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/config"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/objectstore"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/repobrowse"
)

// Only dev/k3s/drill-storage.sh provisions these disposable, loopback-only fixtures.
func TestK3sStorageDrill(t *testing.T) {
	name := os.Getenv("ROCK_STORAGE_DRILL")
	if name == "" {
		t.Skip("requires isolated PostgreSQL and MinIO")
	}
	require.Regexp(t, `^drill[a-f0-9]{12}$`, name)
	port := os.Getenv("DRILL_DB_PORT")
	require.Regexp(t, `^[0-9]+$`, port)
	require.Regexp(t, `^http://127\.0\.0\.1:[0-9]+$`, os.Getenv("ROCK_S3_ENDPOINT"))
	require.Equal(t, name, os.Getenv("ROCK_S3_BUCKET"))
	t.Setenv("ROCK_SOURCE_ROOT", t.TempDir())
	ctx := t.Context()
	cfg := config.Database{DSN: "postgres://rock@127.0.0.1:" + port + "/" + name + "?sslmode=disable"}
	db, err := gorm.Open(cfg.Dialector(nil), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	var current string
	require.NoError(t, db.Raw("SELECT current_database()").Scan(&current).Error)
	require.Equal(t, name, current)
	r := NewRepository(db)
	r.SnapshotObjects, err = objectstore.Load()
	require.NoError(t, err)
	require.NotNil(t, r.SnapshotObjects)
	teamID := uuid.MustParse(os.Getenv("DRILL_TEAM_ID"))
	projectID := uuid.MustParse(os.Getenv("DRILL_PROJECT_ID"))
	if os.Getenv("DRILL_PHASE") == "create" {
		var count int64
		require.NoError(t, db.Model(&projectRow{}).Count(&count).Error)
		require.Zero(t, count)
		now := time.Now().UTC()
		user := seedUser(t, db, "active", "drill@example.org")
		hash, err := account.HashPassword(os.Getenv("DRILL_PASSWORD"))
		require.NoError(t, err)
		uid := uuid.MustParse(user.ID)
		require.NoError(t, r.EnsureLoginAccount(ctx, uid, hash, now))
		require.NoError(t, db.Create(&teamRow{ID: teamID.String(), Slug: name, Name: "存储演练", Status: "active", ConfigVersion: 1}).Error)
		seedMembership(t, db, user.ID, teamID.String(), "developer", "active", now.Add(-time.Minute), nil)
		p := project.Project{ID: projectID, TeamID: teamID, Slug: "drill", Name: "Drill", RepositoryURL: "https://example.invalid/drill.git", DefaultBranch: "main", ConfigVersion: 1, Status: "active", CreatedAt: now, UpdatedAt: now}
		require.NoError(t, r.CreateProject(ctx, p))
		saved, err := r.EnsureGitSnapshot(ctx, p, "main", snapshotCommit, "", uid, func(w io.Writer) (repobrowse.SourceTree, error) {
			return snapshotExport(w, "app/Dockerfile")
		})
		require.NoError(t, err)
		row := gitSnapshotRow{GitSnapshot: saved, TeamID: teamID.String(), ProjectID: projectID.String()}
		for key, code := range map[string]string{row.objectKey("source.tar"): "PreconditionFailed", "outside/forbidden": "AccessDenied"} {
			var apiErr interface{ ErrorCode() string }
			require.ErrorAs(t, r.SnapshotObjects.Create(ctx, key, strings.NewReader("denied")), &apiErr)
			require.Equal(t, code, apiErr.ErrorCode())
		}
	} else {
		require.Equal(t, "read", os.Getenv("DRILL_PHASE"))
	}
	p, err := r.FindProject(ctx, projectID)
	require.NoError(t, err)
	list, err := r.GitSnapshots(ctx, p)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Regexp(t, `^sha256:[0-9a-f]{64}$`, list[0].TreeDigest)
	got, file, err := r.OpenGitSnapshot(ctx, p, list[0].ID)
	require.NoError(t, err)
	defer file.Close()
	require.Equal(t, list[0], got)
	require.NoError(t, repobrowse.WriteDockerContext(ctx, file, got.TreeDigest, "app", "Dockerfile", io.Discard))
}

// Verify a disposable offline copy without running any controllers or accessing Git.
func TestDevStorageCopy(t *testing.T) {
	name := os.Getenv("ROCK_DEV_COPY")
	if name == "" {
		t.Skip("requires dev/k3s/drill-dev-copy.sh")
	}
	require.Regexp(t, `^drill[a-f0-9]{12}$`, name)
	port := os.Getenv("DRILL_DB_PORT")
	require.Regexp(t, `^[0-9]+$`, port)
	require.Regexp(t, `^http://127\.0\.0\.1:[0-9]+$`, os.Getenv("ROCK_S3_ENDPOINT"))
	require.Equal(t, name, os.Getenv("ROCK_S3_BUCKET"))
	cfg := config.Database{DSN: "postgres://postgres@127.0.0.1:" + port + "/" + name + "?sslmode=disable&default_transaction_read_only=on"}
	db, err := gorm.Open(cfg.Dialector(nil), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	ctx := t.Context()
	local, remote := NewRepository(db), NewRepository(db)
	remote.SnapshotObjects, err = objectstore.Load()
	require.NoError(t, err)
	require.NotNil(t, remote.SnapshotObjects)
	root, err := gitSnapshotRoot()
	require.NoError(t, err)
	defer root.Close()
	vault, err := credential.LoadVault(os.Getenv("ROCK_CREDENTIAL_KEYRING_FILE"))
	require.NoError(t, err)
	require.NotNil(t, vault)
	var rows []gitSnapshotRow
	require.NoError(t, db.Find(&rows).Error)
	require.NotEmpty(t, rows)
	for _, row := range rows {
		p, err := local.FindProject(ctx, uuid.MustParse(row.ProjectID))
		require.NoError(t, err)
		require.NotNil(t, p.RepositoryCredentialID)
		access, err := NewRepositoryBrowserSource(local, vault).SyncAccess(ctx, p.TeamID, p.ID)
		require.NoError(t, err)
		if len(access.Secret) == 0 {
			t.Fatal("expected a decryptable Git credential")
		}
		clear(access.Secret)
		plans, err := local.BuildPlans(ctx, p, uuid.Nil)
		require.NoError(t, err)
		require.NotEmpty(t, plans)
		runs, err := local.ListProjectCIRuns(ctx, p.TeamID, p.ID)
		require.NoError(t, err)
		verified := 0
		for _, run := range runs {
			if run.Status != "succeeded" || run.ArtifactDigest == "" {
				continue
			}
			var count int64
			err = db.Table("artifact_origins o").Joins("JOIN artifacts a ON a.id=o.artifact_id AND a.team_id=o.team_id").
				Where("o.project_id=? AND o.run_id=? AND o.commit_sha=? AND a.digest=?", p.ID, run.ID, run.Commit, run.ArtifactDigest).Count(&count).Error
			require.NoError(t, err)
			require.Positive(t, count)
			verified++
		}
		require.Positive(t, verified)
		meta, f, err := local.OpenGitSnapshot(ctx, p, row.ID)
		require.NoError(t, err)
		require.NoError(t, f.Close())
		require.NoError(t, remote.uploadSnapshot(ctx, row, root, row.ID.String()))
		for _, plan := range plans {
			got, src, err := remote.OpenGitSnapshot(ctx, p, row.ID)
			require.NoError(t, err)
			require.True(t, meta == got)
			err = repobrowse.WriteDockerContext(ctx, src, got.TreeDigest, plan.Context, "Dockerfile", io.Discard)
			src.Close()
			require.NoError(t, err)
		}
		t.Logf("files=%d bytes=%d contexts=%d runs=%d verified_artifact_links=%d credential=ok", meta.FileCount, meta.Size, len(plans), len(runs), verified)
	}
}
