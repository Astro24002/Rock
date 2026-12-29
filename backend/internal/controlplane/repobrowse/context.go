package repobrowse

import (
	"archive/tar"
	"context"
	"io"
	"strings"
)

// WriteDockerContext accepts a trusted, pinned tree digest, not a digest from
// the archive. Staging must be private and discarded on any error.
func WriteDockerContext(ctx context.Context, src io.Reader, digest, dir, dockerfile string, staging io.Writer) error {
	if dir == "" || (dir != "." && !validPath(dir)) || dockerfile == "" || !validPath(dockerfile) || digest == "" {
		return ErrInvalid
	}
	prefix := ""
	if dir != "." {
		prefix = dir + "/"
	}
	tr := tar.NewReader(src)
	tw := tar.NewWriter(staging)
	files := make([]SourceFile, 0)
	var total int64
	last := ""
	found := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if len(files) >= 50000 || h.Size < 0 || h.Size > 128<<20 || total+h.Size > 1<<30 {
			return ErrLimit
		}
		total += h.Size
		if h.Typeflag != tar.TypeReg || (h.Mode != 0644 && h.Mode != 0755) || !validPath(h.Name) || h.Name <= last {
			return ErrInvalid
		}
		last = h.Name
		var out io.Writer = io.Discard
		if name, ok := strings.CutPrefix(h.Name, prefix); ok {
			found = found || name == dockerfile
			// Never forward arbitrary PAX headers or ownership from the archive.
			if err := tw.WriteHeader(&tar.Header{Name: name, Mode: h.Mode, Size: h.Size, Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
				return err
			}
			out = tw
		}
		sum, err := copySourceFile(out, tr, h.Size)
		if err != nil {
			return err
		}
		files = append(files, SourceFile{Path: h.Name, Size: h.Size, Executable: h.Mode == 0755, Digest: sum})
	}
	actual, err := treeDigest(files)
	if err != nil {
		return err
	}
	if actual != digest {
		return ErrInvalid
	}
	if !found {
		return ErrNotFound
	}
	return tw.Close()
}
