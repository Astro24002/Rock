package persistence

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/google/uuid"
	"rock/internal/controlplane/repobrowse"
)

// Allow PAX headers, alignment and end markers above the 1 GiB payload.
const snapshotArchiveLimit = 1<<30 + 50000*4096 + 1024

func gitSnapshotRoot() (*os.Root, error) {
	dir := os.Getenv("ROCK_SOURCE_ROOT")
	if !filepath.IsAbs(dir) || filepath.Clean(dir) == "/" {
		return nil, repobrowse.ErrUnavailable
	}
	dir = filepath.Clean(dir)
	actual, err := filepath.EvalSymlinks(dir)
	if err != nil || actual != dir {
		return nil, repobrowse.ErrUnavailable
	}
	return os.OpenRoot(dir)
}

func syncSnapshotDir(root *os.Root) error {
	f, err := root.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

type snapshotWriter struct {
	ctx  context.Context
	dst  io.Writer
	left int64
}

func (w *snapshotWriter) Write(b []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(b)) > w.left {
		return 0, repobrowse.ErrLimit
	}
	w.left -= int64(len(b))
	return w.dst.Write(b)
}

func (row *gitSnapshotRow) stage(ctx context.Context, root *os.Root, name string, export func(io.Writer) (repobrowse.SourceTree, error)) error {
	dir, err := root.OpenRoot(name)
	if err != nil {
		return err
	}
	defer dir.Close()
	f, err := dir.OpenFile("source.tar", os.O_CREATE|os.O_EXCL|os.O_RDWR, 0400)
	if err != nil {
		return err
	}
	defer f.Close()
	archive := sha256.New()
	src, err := export(&snapshotWriter{ctx, io.MultiWriter(f, archive), snapshotArchiveLimit})
	if err != nil {
		return err
	}
	if src.Commit != row.Commit || (row.TreeDigest != "" && row.TreeDigest != src.TreeDigest) {
		return repobrowse.ErrInvalid
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	row.ArchiveHash = archive.Sum(nil)
	row.Size, err = validateSnapshot(ctx, f, src, row.ArchiveHash)
	if err != nil {
		return err
	}
	row.TreeDigest, row.FileCount = src.TreeDigest, len(src.Files)
	if err := f.Sync(); err != nil {
		return err
	}
	manifest, err := dir.OpenFile("manifest.json", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0400)
	if err != nil {
		return err
	}
	defer manifest.Close()
	h := sha256.New()
	if err := json.NewEncoder(io.MultiWriter(manifest, h)).Encode(src); err != nil {
		return err
	}
	row.ManifestHash = h.Sum(nil)
	if err := manifest.Sync(); err != nil {
		return err
	}
	return syncSnapshotDir(dir)
}

// Rebuild the canonical ExportGitTree byte stream into a hash only. This
// checks modes, names, file digests, PAX headers and trailing data without
// extracting a path or buffering file contents.
func validateSnapshot(ctx context.Context, f io.Reader, src repobrowse.SourceTree, archiveHash []byte) (int64, error) {
	if src.Files == nil || len(src.Files) > 50000 {
		return 0, repobrowse.ErrInvalid
	}
	h := sha256.New()
	io.WriteString(h, "rock-source-tree-v1\n")
	if err := json.NewEncoder(h).Encode(src.Files); err != nil {
		return 0, err
	}
	if fmt.Sprintf("sha256:%x", h.Sum(nil)) != src.TreeDigest {
		return 0, repobrowse.ErrInvalid
	}
	h.Reset()
	tr, tw := tar.NewReader(f), tar.NewWriter(h)
	var total int64
	last := ""
	seen := make(map[string]bool)
	for _, item := range src.Files {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if item.Size < 0 || item.Size > 128<<20 || total+item.Size > 1<<30 {
			return 0, repobrowse.ErrLimit
		}
		if item.Path <= last || len(item.Path) > 2048 || !fs.ValidPath(item.Path) || item.Path == "." || strings.ContainsAny(item.Path, "\\\x00\r\n") {
			return 0, repobrowse.ErrInvalid
		}
		for part := item.Path; part != ""; {
			parent, base := filepath.Split(part)
			if strings.EqualFold(base, ".git") || seen[part] {
				return 0, repobrowse.ErrInvalid
			}
			part = strings.TrimSuffix(parent, "/")
		}
		last, seen[item.Path] = item.Path, true
		mode := int64(0644)
		if item.Executable {
			mode = 0755
		}
		header, err := tr.Next()
		if err != nil || header.Typeflag != tar.TypeReg || header.Size != item.Size || header.Name != item.Path || header.Mode != mode {
			return 0, repobrowse.ErrInvalid
		}
		if err := tw.WriteHeader(&tar.Header{Name: item.Path, Mode: mode, Size: item.Size, Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
			return 0, err
		}
		sum := sha256.New()
		if _, err := io.CopyN(io.MultiWriter(tw, sum), tr, item.Size); err != nil {
			return 0, err
		}
		if fmt.Sprintf("sha256:%x", sum.Sum(nil)) != item.Digest {
			return 0, repobrowse.ErrInvalid
		}
		total += item.Size
	}
	if err := tw.Close(); err != nil || !bytes.Equal(h.Sum(nil), archiveHash) {
		return 0, repobrowse.ErrInvalid
	}
	return total, nil
}

func (r *Repository) openSnapshot(ctx context.Context, row gitSnapshotRow) (*os.File, error) {
	root, err := gitSnapshotRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	name := row.ID.String()
	if r.SnapshotObjects != nil {
		// Keep the verified file descriptor, not a persistent local copy. Linux
		// releases the unlinked archive when the last reader closes it.
		name = ".read-" + uuid.NewString()
		if err := root.Mkdir(name, 0700); err != nil {
			return nil, repobrowse.ErrUnavailable
		}
		defer root.RemoveAll(name)
		if err := r.downloadSnapshot(ctx, row, root, name); err != nil {
			return nil, err
		}
	}
	info, err := root.Lstat(name)
	if err != nil || !info.IsDir() {
		return nil, repobrowse.ErrUnavailable
	}
	dir, err := root.OpenRoot(name)
	if err != nil {
		return nil, repobrowse.ErrUnavailable
	}
	defer dir.Close()
	manifest, err := verifiedSnapshotFile(ctx, dir, "manifest.json", row.ManifestHash)
	if err != nil {
		return nil, err
	}
	defer manifest.Close()
	return verifiedSnapshotFile(ctx, dir, "source.tar", row.ArchiveHash)
}

func verifiedSnapshotFile(ctx context.Context, dir *os.Root, name string, digest []byte) (*os.File, error) {
	before, err := dir.Lstat(name)
	if err != nil || !before.Mode().IsRegular() {
		return nil, repobrowse.ErrUnavailable
	}
	f, err := dir.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, repobrowse.ErrUnavailable
	}
	info, err := f.Stat()
	if err != nil || !os.SameFile(before, info) {
		f.Close()
		return nil, repobrowse.ErrUnavailable
	}
	h := sha256.New()
	if _, err := io.Copy(&snapshotWriter{ctx, h, info.Size()}, f); err != nil || !bytes.Equal(h.Sum(nil), digest) {
		f.Close()
		return nil, repobrowse.ErrUnavailable
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
