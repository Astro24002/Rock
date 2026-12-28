package projectci

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/project"
)

func TestBindBuildInputs(t *testing.T) {
	team, pid := uuid.New(), uuid.New()
	now := time.Now().UTC()
	upload := project.Project{ID: pid, TeamID: team, Slug: "site", Name: "Site", ConfigVersion: 1,
		Status: project.StatusActive, Source: project.SourceArchive, CreatedAt: now, UpdatedAt: now}
	repo := upload
	repo.Source, repo.RepositoryURL, repo.DefaultBranch = "", "https://git.example/team/site", "main"
	digest := "sha256:" + strings.Repeat("a", 64)
	git := SourceSnapshot{ID: uuid.New(), TeamID: team, ProjectID: pid, TreeDigest: digest,
		Kind: project.SourceGit, Commit: strings.Repeat("c", 40)}
	archive := SourceSnapshot{ID: uuid.New(), TeamID: team, ProjectID: pid, TreeDigest: digest,
		Kind: project.SourceArchive, UploadID: uuid.New(), ArchiveDigest: "sha256:" + strings.Repeat("b", 64)}
	first := PlanRevision{TeamID: team, ProjectID: pid, PlanID: uuid.New(), Version: 3}
	second := PlanRevision{TeamID: team, ProjectID: pid, PlanID: uuid.New(), Version: 1}
	for _, source := range []SourceSnapshot{git, archive} {
		owner := repo
		if source.Kind == project.SourceArchive {
			owner = upload
		}
		plans := []PlanRevision{first, second}
		inputs, err := BindBuildInputs(owner, source, plans)
		require.NoError(t, err)
		plans[0].Version++
		require.Equal(t, []BuildInput{{Snapshot: source, Plan: first}, {Snapshot: source, Plan: second}}, inputs)
	}
	for _, mutate := range []func(*SourceSnapshot){
		func(s *SourceSnapshot) { s.ID = uuid.Nil },
		func(s *SourceSnapshot) { s.TeamID = uuid.New() },
		func(s *SourceSnapshot) { s.ProjectID = uuid.New() },
		func(s *SourceSnapshot) { s.Kind = "unknown" },
		func(s *SourceSnapshot) { s.TreeDigest = "" },
		func(s *SourceSnapshot) { s.Commit = "main" },
		func(s *SourceSnapshot) { s.UploadID = uuid.New() },
		func(s *SourceSnapshot) { s.ArchiveDigest = digest },
		func(s *SourceSnapshot) { *s = archive; s.Commit = git.Commit },
		func(s *SourceSnapshot) { *s = archive; s.UploadID = uuid.Nil },
		func(s *SourceSnapshot) { *s = archive; s.ArchiveDigest = "sha256:xyz" },
	} {
		s := git
		mutate(&s)
		owner := repo
		if s.Kind == project.SourceArchive {
			owner = upload
		}
		inputs, err := BindBuildInputs(owner, s, []PlanRevision{first})
		require.ErrorIs(t, err, ErrInvalid)
		require.Nil(t, inputs)
	}
	for _, mutate := range []func(*PlanRevision){
		func(p *PlanRevision) { p.PlanID = uuid.Nil },
		func(p *PlanRevision) { p.PlanID = first.PlanID },
		func(p *PlanRevision) { p.TeamID = uuid.New() },
		func(p *PlanRevision) { p.ProjectID = uuid.New() },
		func(p *PlanRevision) { p.Version = 0 },
	} {
		p := second
		mutate(&p)
		inputs, err := BindBuildInputs(repo, git, []PlanRevision{first, p})
		require.ErrorIs(t, err, ErrInvalid)
		require.Nil(t, inputs)
	}
	_, err := BindBuildInputs(repo, archive, []PlanRevision{first})
	require.ErrorIs(t, err, ErrInvalid)
	_, err = BindBuildInputs(upload, git, []PlanRevision{first})
	require.ErrorIs(t, err, ErrInvalid)
	_, err = BindBuildInputs(repo, git, nil)
	require.ErrorIs(t, err, ErrInvalid)
	upload.RepositoryCredentialID = &team
	require.Error(t, upload.Validate())
	repo.Source = project.SourceArchive
	require.Error(t, repo.Validate())
}
