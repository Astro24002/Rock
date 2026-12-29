package persistence

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"path"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/repobrowse"
)

func (s *ProjectCIStore) ImportGitSnapshot(ctx context.Context, p project.Project, user uuid.UUID, branch, commit, tree string) (GitSnapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	return s.EnsureGitSnapshot(ctx, p, branch, commit, tree, user, func(w io.Writer) (repobrowse.SourceTree, error) {
		src := NewRepositoryBrowserSource(s.Repository, s.vault)
		access, err := src.Load(ctx, user, p.TeamID, p.ID)
		if err != nil {
			return repobrowse.SourceTree{}, err
		}
		defer clear(access.Secret)
		if access.Project.RepositoryURL != p.RepositoryURL {
			return repobrowse.SourceTree{}, repobrowse.ErrExpired
		}
		return repobrowse.New(src).ExportGitTree(ctx, access, branch, commit, w)
	})
}

func (s *ProjectCIStore) SnapshotCandidates(ctx context.Context, p project.Project, id uuid.UUID) (repobrowse.CandidateList, error) {
	var list repobrowse.CandidateList
	meta, f, err := s.OpenGitSnapshot(ctx, p, id)
	if err != nil {
		return list, err
	}
	defer f.Close()
	list = repobrowse.CandidateList{Branch: meta.Branch, Commit: meta.Commit, TreeDigest: meta.TreeDigest, Items: []repobrowse.BuildCandidate{}}
	reader := tar.NewReader(f)
	for {
		if err := ctx.Err(); err != nil {
			return list, err
		}
		item, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return list, nil
		}
		if err != nil {
			return list, err
		}
		if path.Base(item.Name) != "Dockerfile" {
			continue
		}
		if len(list.Items) >= 64 {
			return list, repobrowse.ErrLimit
		}
		list.Items = append(list.Items, repobrowse.BuildCandidate{Context: path.Dir(item.Name), Dockerfile: "Dockerfile"})
	}
}
