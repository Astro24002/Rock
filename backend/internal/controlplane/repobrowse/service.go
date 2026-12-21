// Package repobrowse reads committed Git data without creating a worktree or executing repository code.
package repobrowse

import (
	"context"
	"errors"
	"path"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/google/uuid"
	"rock/internal/controlplane/project"
)

var (
	ErrDenied         = errors.New("repository access denied")
	ErrNotFound       = errors.New("repository or path not found")
	ErrCredential     = errors.New("repository credential unavailable")
	ErrUnavailable    = errors.New("repository service unavailable")
	ErrAuthentication = errors.New("repository authentication failed")
	ErrConnection     = errors.New("repository connection failed")
	ErrLimit          = errors.New("repository read limit exceeded")
	ErrInvalid        = errors.New("invalid repository request")
	ErrExpired        = errors.New("repository snapshot expired")
	ErrBusy           = errors.New("repository service busy")
)

type Access struct {
	Project  project.Project
	Username string
	Secret   []byte `json:"-"`
}

// Load rechecks effective membership, project ownership, and the current credential binding.
type Source interface {
	Load(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (Access, error)
}

type Branch struct {
	Name      string    `json:"name"`
	Commit    string    `json:"commit"`
	UpdatedAt time.Time `json:"updated_at"`
}
type Commit struct {
	SHA         string    `json:"sha"`
	Message     string    `json:"message"`
	Author      string    `json:"author"`
	CommittedAt time.Time `json:"committed_at"`
}
type Overview struct {
	SnapshotID     string    `json:"snapshot_id"`
	Branches       []Branch  `json:"branches"`
	DefaultBranch  string    `json:"default_branch"`
	MainBranch     string    `json:"main_branch"`
	Branch         string    `json:"branch"`
	Commit         Commit    `json:"commit"`
	Commits        []Commit  `json:"commits"`
	HistoryLimited bool      `json:"history_limited"`
	Empty          bool      `json:"empty"`
	FetchedAt      time.Time `json:"fetched_at"`
	ExpiresAt      time.Time `json:"expires_at"`
	NextSyncAt     time.Time `json:"next_sync_at"`
	LastSyncError  string    `json:"last_sync_error,omitempty"`
	Cached         bool      `json:"cached"`
	histories      map[string]History
	project        project.Project
}
type Entry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Kind string `json:"kind"`
	Size int64  `json:"size"`
}
type Tree struct {
	Commit    string  `json:"commit"`
	Path      string  `json:"path"`
	Entries   []Entry `json:"entries"`
	Truncated bool    `json:"truncated"`
}
type Blob struct {
	Commit  string `json:"commit"`
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	Content string `json:"content"`
	Preview string `json:"preview"`
}
type snapshot struct {
	id      string
	project project.Project
	repo    *git.Repository
	commit  *object.Commit
	expires time.Time
}
type Service struct {
	source    Source
	mu        sync.Mutex
	snapshots []*snapshot
	slots     chan struct{}
	engine    *engine
	syncMu    sync.Mutex
	pending   map[uuid.UUID]*syncCall
	local     map[uuid.UUID]localEntry
}

func New(source Source) *Service {
	return &Service{source: source, slots: make(chan struct{}, 2), engine: newEngine(nil), pending: make(map[uuid.UUID]*syncCall), local: make(map[uuid.UUID]localEntry)}
}

func sameProject(a, b project.Project) bool {
	if a.ID != b.ID || a.TeamID != b.TeamID || a.ConfigVersion != b.ConfigVersion || a.RepositoryURL != b.RepositoryURL {
		return false
	}
	if a.RepositoryCredentialID == nil || b.RepositoryCredentialID == nil {
		return a.RepositoryCredentialID == nil && b.RepositoryCredentialID == nil
	}
	return *a.RepositoryCredentialID == *b.RepositoryCredentialID
}

func (s *Service) Inspect(ctx context.Context, actor, team, id uuid.UUID, branch string) (Overview, error) {
	return s.inspect(ctx, actor, team, id, branch, s.source.Load)
}

type accessLoader func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (Access, error)

func (s *Service) inspect(ctx context.Context, actor, team, id uuid.UUID, branch string, load accessLoader) (Overview, error) {
	if len(branch) > 255 || (branch != "" && plumbing.NewBranchReferenceName(branch).Validate() != nil) {
		return Overview{}, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	access, err := load(ctx, actor, team, id)
	if err != nil {
		return Overview{}, err
	}
	defer clear(access.Secret)
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		return Overview{}, ErrBusy
	}
	result, repo, commit, err := s.engine.inspect(ctx, access, branch)
	if err != nil {
		return Overview{}, err
	}
	// Do not publish a snapshot if authorization changed during the network request.
	current, err := load(ctx, actor, team, id)
	clear(current.Secret)
	if err != nil {
		return Overview{}, err
	}
	if !sameProject(access.Project, current.Project) {
		return Overview{}, ErrExpired
	}
	result.FetchedAt = time.Now().UTC()
	result.project = access.Project
	if result.Empty {
		return result, nil
	}
	result.SnapshotID = uuid.NewString()
	result.ExpiresAt = result.FetchedAt.Add(5 * time.Minute)
	value := &snapshot{id: result.SnapshotID, project: access.Project, repo: repo, commit: commit, expires: result.ExpiresAt}
	s.mu.Lock()
	defer s.mu.Unlock()
	live := make([]*snapshot, 0, 4)
	for _, old := range s.snapshots {
		if old.expires.After(result.FetchedAt) {
			live = append(live, old)
		}
	}
	if len(live) >= 4 {
		live = live[len(live)-3:]
	}
	s.snapshots = append(live, value)
	return result, nil
}

func (s *Service) resolve(ctx context.Context, actor, team, id uuid.UUID, token string) (*snapshot, error) {
	if _, err := uuid.Parse(token); err != nil {
		return nil, ErrInvalid
	}
	access, err := s.source.Load(ctx, actor, team, id)
	clear(access.Secret)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range s.snapshots {
		if v.id == token && v.expires.After(time.Now()) && sameProject(v.project, access.Project) {
			return v, nil
		}
	}
	return nil, ErrExpired
}
func validPath(value string) bool {
	return len(value) <= 2048 && utf8.ValidString(value) && !strings.ContainsAny(value, "\\\x00\r\n") && (value == "" || (path.Clean(value) == value && value != "." && !strings.HasPrefix(value, "/") && value != ".." && !strings.HasPrefix(value, "../")))
}
func (s *Service) Tree(ctx context.Context, actor, team, id uuid.UUID, token, name string) (Tree, error) {
	if !validPath(name) {
		return Tree{}, ErrInvalid
	}
	v, err := s.resolve(ctx, actor, team, id, token)
	if err != nil {
		return Tree{}, err
	}
	tree, err := v.commit.Tree()
	if err != nil {
		return Tree{}, ErrConnection
	}
	if name != "" {
		tree, err = tree.Tree(name)
		if err != nil {
			return Tree{}, ErrNotFound
		}
	}
	entries := append([]object.TreeEntry(nil), tree.Entries...)
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if (a.Mode == filemode.Dir) != (b.Mode == filemode.Dir) {
			return a.Mode == filemode.Dir
		}
		return a.Name < b.Name
	})
	result := Tree{Commit: v.commit.Hash.String(), Path: name, Entries: []Entry{}, Truncated: len(entries) > 2000}
	if len(entries) > 2000 {
		entries = entries[:2000]
	}
	for _, e := range entries {
		kind, size := "file", int64(0)
		switch e.Mode {
		case filemode.Dir:
			kind = "directory"
		case filemode.Submodule:
			kind = "submodule"
		case filemode.Symlink:
			kind = "symlink"
		}
		if kind == "file" || kind == "symlink" {
			size, err = v.repo.Storer.EncodedObjectSize(e.Hash)
			if err != nil {
				return Tree{}, ErrConnection
			}
		}
		result.Entries = append(result.Entries, Entry{Name: e.Name, Path: path.Join(name, e.Name), Kind: kind, Size: size})
	}
	return result, nil
}
func (s *Service) Blob(ctx context.Context, actor, team, id uuid.UUID, token, name string) (Blob, error) {
	if name == "" || !validPath(name) {
		return Blob{}, ErrInvalid
	}
	v, err := s.resolve(ctx, actor, team, id, token)
	if err != nil {
		return Blob{}, err
	}
	tree, err := v.commit.Tree()
	if err != nil {
		return Blob{}, ErrConnection
	}
	e, err := tree.FindEntry(name)
	if err != nil || e.Mode == filemode.Dir || e.Mode == filemode.Submodule {
		return Blob{}, ErrNotFound
	}
	obj, err := v.repo.BlobObject(e.Hash)
	if err != nil {
		return Blob{}, ErrNotFound
	}
	result := Blob{Commit: v.commit.Hash.String(), Path: name, Size: obj.Size, Preview: "text"}
	if e.Mode == filemode.Symlink {
		result.Preview = "symlink"
		return result, nil
	}
	if obj.Size > 256*1024 {
		result.Preview = "too_large"
		return result, nil
	}
	r, err := obj.Reader()
	if err != nil {
		return Blob{}, ErrConnection
	}
	defer r.Close()
	data, err := readPreview(r)
	if err != nil {
		return Blob{}, ErrConnection
	}
	if !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0 {
		result.Preview = "binary"
		return result, nil
	}
	result.Content = string(data)
	return result, nil
}
