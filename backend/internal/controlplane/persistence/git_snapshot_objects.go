package persistence

import (
	"context"
	"io"
	"os"

	"rock/internal/controlplane/repobrowse"
)

func (row gitSnapshotRow) objectKey(file string) string {
	return "sources/v1/" + row.TeamID + "/" + row.ProjectID + "/" + row.ID.String() + "/" + file
}

// The manifest is uploaded last. The database, not the presence of an
// object or a prefix, determines whether a snapshot is available.
var snapshotFiles = [...]struct {
	name  string
	limit int64
}{
	{"source.tar", snapshotArchiveLimit},
	{"manifest.json", 128 << 20},
}

func (r *Repository) uploadSnapshot(ctx context.Context, row gitSnapshotRow, root *os.Root, stage string) error {
	for _, part := range snapshotFiles {
		f, err := root.Open(stage + "/" + part.name)
		if err != nil {
			return repobrowse.ErrUnavailable
		}
		info, err := f.Stat()
		if err != nil || info.Size() > part.limit {
			f.Close()
			return repobrowse.ErrLimit
		}
		err = r.SnapshotObjects.Create(ctx, row.objectKey(part.name), f)
		f.Close()
		if err != nil {
			return repobrowse.ErrUnavailable
		}
	}
	return nil
}

func (r *Repository) downloadSnapshot(ctx context.Context, row gitSnapshotRow, root *os.Root, stage string) error {
	for _, part := range snapshotFiles {
		body, err := r.SnapshotObjects.Open(ctx, row.objectKey(part.name))
		if err != nil {
			return repobrowse.ErrUnavailable
		}
		f, err := root.OpenFile(stage+"/"+part.name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0400)
		if err != nil {
			body.Close()
			return repobrowse.ErrUnavailable
		}
		_, err = io.Copy(&snapshotWriter{ctx, f, part.limit}, body)
		body.Close()
		if closeErr := f.Close(); err != nil || closeErr != nil {
			return repobrowse.ErrUnavailable
		}
	}
	return nil
}
