package repobrowse

import (
	"archive/tar"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
)

type SourceFile struct {
	Path       string `json:"path"`
	Executable bool   `json:"executable"`
	Size       int64  `json:"size"`
	Digest     string `json:"digest"`
}

type SourceTree struct {
	Commit     string       `json:"commit"`
	TreeDigest string       `json:"tree_digest"`
	Files      []SourceFile `json:"files"`
}

// ExportGitTree is for trusted importers with an already authorized Access.
// Only publish the staging writer after success and a fresh authorization check.
func (s *Service) ExportGitTree(ctx context.Context, access Access, branch, sha string, staging io.Writer) (SourceTree, error) {
	if staging == nil {
		return SourceTree{}, ErrInvalid
	}
	return s.withGitCommit(ctx, access, branch, sha, func(c *object.Commit) (SourceTree, error) { return exportTree(ctx, c, staging) })
}

func (s *Service) withGitCommit(ctx context.Context, access Access, branch, sha string, read func(*object.Commit) (SourceTree, error)) (SourceTree, error) {
	if branch == "" || len(branch) > 255 || plumbing.NewBranchReferenceName(branch).Validate() != nil || !plumbing.IsHash(sha) || sha != strings.ToLower(sha) {
		return SourceTree{}, ErrInvalid
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		return SourceTree{}, ErrBusy
	}
	view, repo, _, err := s.engine.inspect(ctx, access, branch)
	if err != nil {
		return SourceTree{}, err
	}
	// Objects belonging only to a different branch must not be selectable.
	for _, c := range view.Commits {
		if c.SHA == sha {
			commit, err := repo.CommitObject(plumbing.NewHash(sha))
			if err != nil {
				return SourceTree{}, ErrNotFound
			}
			return read(commit)
		}
	}
	return SourceTree{}, ErrNotFound
}

func exportTree(ctx context.Context, commit *object.Commit, dst io.Writer) (SourceTree, error) {
	root, err := commit.Tree()
	if err != nil {
		return SourceTree{}, ErrConnection
	}
	type entry struct {
		name string
		item object.TreeEntry
	}
	var files []entry
	seen := make(map[string]bool)
	var walk func(*object.Tree, string) error
	walk = func(tree *object.Tree, prefix string) error {
		for _, item := range tree.Entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := prefix + item.Name
			if len(seen) >= 50000 {
				return ErrLimit
			}
			if item.Name == "" || strings.Contains(item.Name, "/") || strings.EqualFold(item.Name, ".git") || !validPath(name) || seen[name] {
				return ErrInvalid
			}
			seen[name] = true
			switch item.Mode {
			case filemode.Dir:
				sub, err := tree.Tree(item.Name)
				if err != nil {
					return ErrConnection
				}
				if err := walk(sub, name+"/"); err != nil {
					return err
				}
			case filemode.Regular, filemode.Executable:
				files = append(files, entry{name, item})
			default:
				return ErrInvalid
			}
		}
		return nil
	}
	if err := walk(root, ""); err != nil {
		return SourceTree{}, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].name < files[j].name })
	result := SourceTree{Commit: commit.Hash.String(), Files: make([]SourceFile, 0, len(files))}
	tw := tar.NewWriter(dst)
	var total int64
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return SourceTree{}, err
		}
		blob, err := root.TreeEntryFile(&f.item)
		if err != nil {
			return SourceTree{}, ErrConnection
		}
		if blob.Size < 0 || blob.Size > 128<<20 || total+blob.Size > 1<<30 {
			return SourceTree{}, ErrLimit
		}
		total += blob.Size
		meta := SourceFile{Path: f.name, Executable: f.item.Mode == filemode.Executable, Size: blob.Size}
		mode := int64(0644)
		if meta.Executable {
			mode = 0755
		}
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Mode: mode, Size: blob.Size, Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
			return SourceTree{}, err
		}
		r, err := blob.Reader()
		if err != nil {
			return SourceTree{}, ErrConnection
		}
		meta.Digest, err = copySourceFile(tw, r, blob.Size)
		closeErr := r.Close()
		if err != nil {
			return SourceTree{}, err
		}
		if closeErr != nil {
			return SourceTree{}, ErrConnection
		}
		result.Files = append(result.Files, meta)
	}
	if err := tw.Close(); err != nil {
		return SourceTree{}, err
	}
	result.TreeDigest, err = treeDigest(result.Files)
	if err != nil {
		return SourceTree{}, err
	}
	return result, nil
}

func treeDigest(files []SourceFile) (string, error) {
	h := sha256.New()
	io.WriteString(h, "rock-source-tree-v1\n")
	if err := json.NewEncoder(h).Encode(files); err != nil {
		return "", err
	}
	return fmt.Sprintf("sha256:%x", h.Sum(nil)), nil
}

func copySourceFile(dst io.Writer, r io.Reader, size int64) (string, error) {
	br := bufio.NewReader(r)
	prefix, err := br.Peek(128)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if strings.HasPrefix(string(prefix), "version https://git-lfs.github.com/spec/v1") || strings.HasPrefix(string(prefix), "version https://hawser.github.com/spec/v1") {
		return "", ErrInvalid
	}
	h := sha256.New()
	if _, err := io.CopyN(io.MultiWriter(dst, h), br, size); err != nil {
		return "", err
	}
	return fmt.Sprintf("sha256:%x", h.Sum(nil)), nil
}
