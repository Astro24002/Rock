package repobrowse

import (
	"context"
	"io"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/google/uuid"
)

type BuildCandidate struct {
	Context    string `json:"context"`
	Dockerfile string `json:"dockerfile"`
	Port       int    `json:"port,omitempty"`
}

type CandidateList struct {
	Branch     string           `json:"branch"`
	Commit     string           `json:"commit"`
	TreeDigest string           `json:"tree_digest"`
	Items      []BuildCandidate `json:"items"`
}

// Candidates is an explicit read, independent of the periodic branch cache.
// Return hints only, never file contents or executable instructions.
func (s *Service) Candidates(ctx context.Context, actor, team, id uuid.UUID, branch, sha string) (CandidateList, error) {
	ctx, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	a, err := s.source.Load(ctx, actor, team, id)
	if err != nil {
		return CandidateList{}, err
	}
	defer clear(a.Secret)
	items := []BuildCandidate{}
	tree, err := s.withGitCommit(ctx, a, branch, sha, func(commit *object.Commit) (SourceTree, error) {
		tree, err := exportTree(ctx, commit, io.Discard)
		if err != nil {
			return SourceTree{}, err
		}
		for _, file := range tree.Files {
			if path.Base(file.Path) != "Dockerfile" {
				continue
			}
			if len(items) >= 64 {
				return SourceTree{}, ErrLimit
			}
			item := BuildCandidate{Context: path.Dir(file.Path), Dockerfile: "Dockerfile"}
			if file.Size <= 64<<10 {
				f, err := commit.File(file.Path)
				if err != nil {
					return SourceTree{}, ErrConnection
				}
				content, err := f.Contents()
				if err != nil {
					return SourceTree{}, ErrConnection
				}
				item.Port = exposedTCP(content)
			}
			items = append(items, item)
		}
		return tree, nil
	})
	if err != nil {
		return CandidateList{}, err
	}
	current, err := s.source.Load(ctx, actor, team, id)
	clear(current.Secret)
	if err != nil {
		return CandidateList{}, err
	}
	if !sameProject(a.Project, current.Project) {
		return CandidateList{}, ErrExpired
	}
	return CandidateList{Branch: branch, Commit: tree.Commit, TreeDigest: tree.TreeDigest, Items: items}, nil
}

// Suggest a port only for a single literal TCP EXPOSE in the final stage.
func exposedTCP(content string) int {
	if strings.Contains(content, "<<") || strings.Contains(content, "# escape=") {
		return 0
	}
	stage, continued := false, false
	port := 0
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		skip := continued
		continued = strings.HasSuffix(line, `\`)
		if skip {
			continue
		}
		fields := strings.Fields(line)
		switch strings.ToUpper(fields[0]) {
		case "FROM":
			stage = true
			port = 0
		case "EXPOSE":
			if !stage || port != 0 || len(fields) != 2 || continued {
				port = -1
				continue
			}
			v, err := strconv.ParseUint(strings.TrimSuffix(strings.ToLower(fields[1]), "/tcp"), 10, 16)
			if err != nil || v == 0 {
				port = -1
				continue
			}
			port = int(v)
		}
	}
	return max(port, 0)
}
