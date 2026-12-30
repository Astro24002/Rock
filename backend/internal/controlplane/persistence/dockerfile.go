package persistence

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm/clause"
	oci "rock/internal/controlplane/platformartifact"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/repobrowse"
)

func (r *Repository) dockerDestination(ctx context.Context, p project.Project, grantID, image string) (platformRegistry, platformGrant, string, error) {
	var grant platformGrant
	var reg platformRegistry
	db := r.db.WithContext(ctx)
	// Keep the authorized destination stable until the run and its outbox commit.
	lock := clause.Locking{Strength: "UPDATE"}
	if db.Clauses(lock).Where("id=? AND team_id=?", grantID, p.TeamID.String()).Take(&grant).Error != nil ||
		db.Clauses(lock).Where("registry_key=? AND category='image'", grant.RegistryKey).Take(&reg).Error != nil || !strings.HasPrefix(reg.Endpoint, "https://") {
		return reg, grant, "", projectci.ErrCredential
	}
	path := strings.TrimPrefix(reg.Endpoint, "https://") + "/" + grant.Namespace + "/" + image
	if len(path) > 1024 || oci.ValidateTarget(path+":rock-00000000-00000000", reg.Endpoint, grant.Namespace) != nil {
		return reg, grant, "", projectci.ErrInvalid
	}
	return reg, grant, path, nil
}

func (r *Repository) DockerfileConfig(ctx context.Context, p project.Project, id uuid.UUID, commit string, d projectci.DockerfileRequest) (projectci.Config, error) {
	var cfg projectci.Config
	if !d.Valid() || !projectci.ValidCommit(commit) {
		return cfg, projectci.ErrInvalid
	}
	reg, grant, path, err := r.dockerDestination(ctx, p, d.Grant, d.Image)
	if err != nil {
		return cfg, err
	}
	host := strings.TrimPrefix(reg.Endpoint, "https://")
	target := fmt.Sprintf("%s:rock-%.8s-%.8s", path, commit, id.String())
	cfg = projectci.Config{TeamID: p.TeamID, ProjectID: p.ID, Template: projectci.DockerfileTemplate, DefinitionVersion: 1, Version: 1, Enabled: true, UpdatedAt: time.Now().UTC(), Namespace: os.Getenv("ROCK_POD_NAMESPACE"), RegistryKey: "platform:" + grant.ID, RegistryVersion: reg.Version, Environment: map[string]string{"registry": host, "registry-namespace": grant.Namespace}, Dockerfile: &projectci.DockerfileBuild{DockerfileRequest: d, Target: target, GrantVersion: grant.Version, Builder: os.Getenv("ROCK_CI_BUILDER"), Publisher: os.Getenv("ROCK_CI_PUBLISHER")}}
	cfg.Dockerfile.ContextBucket = os.Getenv("ROCK_CI_S3_BUCKET")
	return cfg, nil
}

func (s *ProjectCIStore) buildRegistry(ctx context.Context, run projectci.Run) (platformRegistry, error) {
	var empty platformRegistry
	cfg := run.Configuration
	d := cfg.Dockerfile
	if d == nil || !projectci.BuildEnabled(run.ProjectID) || cfg.Namespace != os.Getenv("ROCK_POD_NAMESPACE") || !s.TeamDispatchAllowed(ctx, run.TeamID.String(), run.ID.String()) {
		return empty, projectci.ErrCredential
	}
	user, err := s.FindUser(ctx, run.RequestedBy)
	if err != nil || !user.IsActive() {
		return empty, projectci.ErrCredential
	}
	member, err := s.FindEffectiveMembership(ctx, run.RequestedBy, run.TeamID, time.Now().UTC())
	if err != nil || !member.Membership.Role.CanDevelop() {
		return empty, projectci.ErrCredential
	}
	p, err := s.FindProject(ctx, run.ProjectID)
	if err != nil || p.TeamID != run.TeamID || p.Status != project.StatusActive || p.RepositoryURL != run.RepositoryURL {
		return empty, projectci.ErrCredential
	}
	if d.PlanID != "" {
		var n int64
		if err := s.planQuery(ctx, p).Where("id=? AND current_name IS NOT NULL AND enabled=?", d.PlanID, true).Count(&n).Error; err != nil || n != 1 {
			return empty, projectci.ErrPlanChanged
		}
	}
	reg, g, err := copyEndpoint(s.db.WithContext(ctx), run.TeamID.String(), d.Target, true, d.Grant)
	if err != nil || reg.Version != cfg.RegistryVersion || g.Version != d.GrantVersion || g.Namespace != cfg.Environment["registry-namespace"] || reg.Endpoint != "https://"+cfg.Environment["registry"] {
		return empty, projectci.ErrCredential
	}
	return reg, nil
}

func (s *ProjectCIStore) AuthorizeBuild(ctx context.Context, run projectci.Run) error {
	_, err := s.buildRegistry(ctx, run)
	return err
}

func (s *ProjectCIStore) BuildAccess(ctx context.Context, run projectci.Run) (oci.Access, error) {
	reg, err := s.buildRegistry(ctx, run)
	if err != nil {
		return oci.Access{}, err
	}
	return s.platformAccess(reg)
}

func (s *ProjectCIStore) BuildSource(ctx context.Context, run projectci.Run) ([]byte, error) {
	if _, err := s.buildRegistry(ctx, run); err != nil {
		return nil, err
	}
	d := run.Configuration.Dockerfile
	if d.SnapshotID != "" {
		id, err := uuid.Parse(d.SnapshotID)
		if err != nil {
			return nil, projectci.ErrInvalid
		}
		p, err := s.FindProject(ctx, run.ProjectID)
		if err != nil || p.TeamID != run.TeamID || p.RepositoryURL != run.RepositoryURL {
			return nil, projectci.ErrInvalid
		}
		meta, f, err := s.OpenGitSnapshot(ctx, p, id)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		if meta.Branch != run.Branch || meta.Commit != run.Commit || meta.TreeDigest != d.Tree {
			return nil, projectci.ErrInvalid
		}
		return s.compressBuildSource(ctx, run, f)
	}
	src := NewRepositoryBrowserSource(s.Repository, s.vault)
	a, err := src.Load(ctx, run.RequestedBy, run.TeamID, run.ProjectID)
	if err != nil {
		return nil, err
	}
	defer clear(a.Secret)
	if a.Project.RepositoryURL != run.RepositoryURL {
		return nil, projectci.ErrCredential
	}
	f, err := os.CreateTemp("", "rock-ci-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	tree, err := repobrowse.New(src).ExportGitTree(ctx, a, run.Branch, run.Commit, f)
	if err != nil {
		return nil, err
	}
	if tree.TreeDigest != d.Tree || tree.Commit != run.Commit {
		return nil, projectci.ErrInvalid
	}
	if _, err = f.Seek(0, 0); err != nil {
		return nil, err
	}
	return s.compressBuildSource(ctx, run, f)
}

func (s *ProjectCIStore) compressBuildSource(ctx context.Context, run projectci.Run, f *os.File) ([]byte, error) {
	data, err := compressContext(ctx, f, run.Configuration.Dockerfile)
	if err != nil {
		return nil, err
	}
	if _, err := s.buildRegistry(ctx, run); err != nil {
		return nil, err
	}
	return data, nil
}

func compressContext(ctx context.Context, f *os.File, d *projectci.DockerfileBuild) ([]byte, error) {
	buf := contextBuffer{limit: d.MaxCompressedBytes()}
	gz := gzip.NewWriter(&buf)
	if err := repobrowse.WriteDockerContext(ctx, f, d.Tree, d.Context, "Dockerfile", gz); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type contextBuffer struct {
	bytes.Buffer
	limit int
}

func (b *contextBuffer) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.Len() {
		return 0, repobrowse.ErrLimit
	}
	return b.Buffer.Write(p)
}
