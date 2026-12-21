package repobrowse

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/storage"
	"github.com/go-git/go-git/v5/storage/memory"
)

// Bound decoded data as well as HTTP pack size. No checkout, hooks, alternates, or submodules.
type limitedStorage struct {
	storage.Storer
	ctx     context.Context
	written int64
	objects int
}

func newLimitedStorage(ctx context.Context) *limitedStorage {
	return &limitedStorage{Storer: memory.NewStorage(), ctx: ctx}
}
func (s *limitedStorage) SetEncodedObject(o plumbing.EncodedObject) (plumbing.Hash, error) {
	if err := s.ctx.Err(); err != nil {
		return plumbing.ZeroHash, err
	}
	s.objects++
	s.written += o.Size()
	if s.objects > 100000 || s.written > 64*1024*1024 {
		return plumbing.ZeroHash, ErrLimit
	}
	return s.Storer.SetEncodedObject(o)
}

type packWriter struct {
	buffer bytes.Buffer
	store  *limitedStorage
	closed bool
}

func (s *limitedStorage) PackfileWriter() (io.WriteCloser, error) { return &packWriter{store: s}, nil }
func (w *packWriter) Write(p []byte) (int, error) {
	if err := w.store.ctx.Err(); err != nil {
		return 0, err
	}
	if w.buffer.Len()+len(p) > 32*1024*1024 {
		return 0, ErrLimit
	}
	return w.buffer.Write(p)
}

// Inspect sizes before the SDK allocates decoded objects or resolves deltas.
func (w *packWriter) Close() error {
	if w.closed {
		return nil
	}
	w.closed = true
	defer w.buffer.Reset()
	scanner := packfile.NewScanner(bytes.NewReader(w.buffer.Bytes()))
	defer scanner.Close()
	_, count, err := scanner.Header()
	if err != nil {
		return err
	}
	if count > 100000 {
		return ErrLimit
	}
	var decoded int64
	for i := uint32(0); i < count; i++ {
		if err := w.store.ctx.Err(); err != nil {
			return err
		}
		h, err := scanner.NextObjectHeader()
		if err != nil {
			return err
		}
		if h.Length < 0 || h.Length > 16*1024*1024 {
			return ErrLimit
		}
		prefix := &deltaPrefix{}
		if _, _, err = scanner.NextObject(prefix); err != nil {
			return err
		}
		size := h.Length
		if h.Type.IsDelta() {
			r := bytes.NewReader(prefix.data)
			if _, err := binary.ReadUvarint(r); err != nil {
				return err
			}
			target, err := binary.ReadUvarint(r)
			if err != nil {
				return err
			}
			if target > 16*1024*1024 {
				return ErrLimit
			}
			size = int64(target)
		}
		decoded += size
		if decoded > 64*1024*1024 {
			return ErrLimit
		}
	}
	parseScanner := packfile.NewScanner(bytes.NewReader(w.buffer.Bytes()))
	defer parseScanner.Close()
	parser, err := packfile.NewParserWithStorage(parseScanner, w.store)
	if err != nil {
		return err
	}
	_, err = parser.Parse()
	return err
}

type deltaPrefix struct{ data []byte }

func (p *deltaPrefix) Write(value []byte) (int, error) {
	n := len(value)
	if len(p.data) < 20 {
		count := 20 - len(p.data)
		if count > len(value) {
			count = len(value)
		}
		p.data = append(p.data, value[:count]...)
	}
	return n, nil
}
