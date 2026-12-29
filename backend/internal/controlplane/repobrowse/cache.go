package repobrowse

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/google/uuid"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/task"
)

const SyncInterval = 30 * time.Minute

type History struct {
	Commits []Commit `json:"commits"`
	Limited bool     `json:"limited"`
}

// LocalState stores only committed metadata, never Git credentials or file contents.
type LocalState struct {
	Overview  Overview           `json:"overview"`
	Histories map[string]History `json:"histories"`
}

type SyncTarget struct {
	TeamID    uuid.UUID
	ProjectID uuid.UUID
}

type LocalStore interface {
	ReadLocal(context.Context, project.Project) (*LocalState, error)
	SaveLocal(context.Context, project.Project, LocalState) error
	RecordSyncFailure(context.Context, project.Project, time.Time, string) error
	DueRepositories(context.Context, time.Time) ([]SyncTarget, error)
	SyncAccess(context.Context, uuid.UUID, uuid.UUID) (Access, error)
}

type localEntry struct {
	project project.Project
	state   LocalState
}

type syncCall struct {
	done chan struct{}
	err  error
}

func ConfigKey(p project.Project) string {
	value, _ := json.Marshal([]any{p.ID, p.TeamID, p.ConfigVersion, p.RepositoryURL, p.DefaultBranch, p.RepositoryCredentialID})
	sum := sha256.Sum256(value)
	return hex.EncodeToString(sum[:])
}

func (s *Service) readLocal(ctx context.Context, p project.Project) (*LocalState, error) {
	if store, ok := s.source.(LocalStore); ok {
		return store.ReadLocal(ctx, p)
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	entry, ok := s.local[p.ID]
	if !ok || ConfigKey(entry.project) != ConfigKey(p) {
		return nil, nil
	}
	value := entry.state
	return &value, nil
}

// Read never contacts Git when a local copy exists, including when it is overdue.
// The background synchronizer owns periodic updates; force explicitly waits for Git.
func (s *Service) Read(ctx context.Context, actor, team, id uuid.UUID, branch string, force bool) (Overview, error) {
	if len(branch) > 255 || (branch != "" && plumbing.NewBranchReferenceName(branch).Validate() != nil) {
		return Overview{}, ErrInvalid
	}
	access, err := s.source.Load(ctx, actor, team, id)
	clear(access.Secret)
	if err != nil {
		return Overview{}, err
	}
	value, err := s.readLocal(ctx, access.Project)
	if err != nil {
		return Overview{}, err
	}
	cached := value != nil && !force
	if !cached {
		if err := s.synchronize(ctx, actor, access.Project, s.source.Load); err != nil {
			return Overview{}, err
		}
		// A caller waiting for a concurrent sync must still have access afterwards.
		current, err := s.source.Load(ctx, actor, team, id)
		clear(current.Secret)
		if err != nil {
			return Overview{}, err
		}
		value, err = s.readLocal(ctx, current.Project)
		if err != nil {
			return Overview{}, err
		}
		if value == nil {
			return Overview{}, ErrExpired
		}
		access.Project = current.Project
	}
	result := value.Overview
	result.Cached = cached
	if result.Empty {
		return result, nil
	}
	// Older caches pinned MainBranch to the project creation default even
	// when Git advertised a different HEAD. Never reorder shared cache slices.
	if remote := result.DefaultBranch; remote != "" && remote != result.MainBranch && len(value.Histories[remote].Commits) > 0 {
		result.MainBranch = remote
		result.Branches = append([]Branch(nil), result.Branches...)
		result.sortBranches()
	}
	if branch == "" {
		branch = result.MainBranch
	}
	history, ok := value.Histories[branch]
	if !ok && force {
		branch = result.MainBranch
		history, ok = value.Histories[branch]
	}
	if !ok || len(history.Commits) == 0 {
		return Overview{}, ErrNotFound
	}
	result.Branch, result.Commits, result.Commit, result.HistoryLimited = branch, history.Commits, history.Commits[0], history.Limited
	s.attachSnapshot(&result, access.Project)
	return result, nil
}

func (s *Service) synchronize(ctx context.Context, actor uuid.UUID, p project.Project, load accessLoader) error {
	s.syncMu.Lock()
	if pending := s.pending[p.ID]; pending != nil {
		s.syncMu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-pending.done:
			return pending.err
		}
	}
	pending := &syncCall{done: make(chan struct{})}
	s.pending[p.ID] = pending
	s.syncMu.Unlock()
	err := s.syncRepository(ctx, actor, p, load)
	s.syncMu.Lock()
	pending.err = err
	delete(s.pending, p.ID)
	close(pending.done)
	s.syncMu.Unlock()
	return err
}

func (s *Service) syncRepository(ctx context.Context, actor uuid.UUID, p project.Project, load accessLoader) error {
	result, err := s.inspect(ctx, actor, p.TeamID, p.ID, "", load)
	if err != nil {
		// Failed synchronization must not replace the last successful local state.
		if store, ok := s.source.(LocalStore); ok {
			failureCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			if saveErr := store.RecordSyncFailure(failureCtx, p, time.Now().UTC(), syncErrorCode(err)); saveErr != nil {
				return ErrUnavailable
			}
		}
		return err
	}
	p = result.project
	result.NextSyncAt = result.FetchedAt.Add(SyncInterval)
	state := LocalState{Overview: result, Histories: result.histories}
	state.Overview.histories = nil
	state.Overview.SnapshotID = ""
	state.Overview.ExpiresAt = time.Time{}
	if store, ok := s.source.(LocalStore); ok {
		if err := store.SaveLocal(ctx, p, state); err != nil {
			failureCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			_ = store.RecordSyncFailure(failureCtx, p, time.Now().UTC(), syncErrorCode(err))
			return err
		}
		return nil
	}
	s.syncMu.Lock()
	s.local[p.ID] = localEntry{project: p, state: state}
	s.syncMu.Unlock()
	return nil
}

func syncErrorCode(err error) string {
	switch {
	case errors.Is(err, ErrAuthentication), errors.Is(err, ErrCredential):
		return "REPOSITORY_CREDENTIAL_UNAVAILABLE"
	case errors.Is(err, ErrLimit):
		return "REPOSITORY_LIMIT_EXCEEDED"
	case errors.Is(err, ErrBusy):
		return "REPOSITORY_BUSY"
	default:
		return "REPOSITORY_SYNC_FAILED"
	}
}

// File APIs retain their bounded, short-lived snapshots independently of metadata.
// A persisted metadata response after restart may require a forced refresh for files.
func (s *Service) attachSnapshot(result *Overview, p project.Project) {
	s.mu.Lock()
	defer s.mu.Unlock()
	result.SnapshotID, result.ExpiresAt = "", time.Time{}
	now := time.Now().UTC()
	for _, existing := range s.snapshots {
		if !existing.expires.After(now) || !sameProject(existing.project, p) {
			continue
		}
		commit, err := existing.repo.CommitObject(plumbing.NewHash(result.Commit.SHA))
		if err != nil {
			continue
		}
		if existing.commit.Hash == commit.Hash {
			result.SnapshotID, result.ExpiresAt = existing.id, existing.expires
			return
		}
		value := &snapshot{id: uuid.NewString(), project: p, repo: existing.repo, commit: commit, expires: existing.expires}
		if len(s.snapshots) >= 4 {
			s.snapshots = s.snapshots[len(s.snapshots)-3:]
		}
		s.snapshots = append(s.snapshots, value)
		result.SnapshotID, result.ExpiresAt = value.id, value.expires
		return
	}
}

// Run synchronizes previously initialized repositories even without an open browser.
func (s *Service) Run(ctx context.Context, report task.Report) {
	task.Poll(ctx, time.Minute, 1, func(ctx context.Context) error {
		return s.SyncDue(ctx, time.Now().UTC())
	}, report)
}

func (s *Service) SyncDue(ctx context.Context, now time.Time) error {
	store, ok := s.source.(LocalStore)
	if !ok {
		return ErrUnavailable
	}
	targets, err := store.DueRepositories(ctx, now.Add(-SyncInterval))
	if err != nil {
		return err
	}
	load := func(ctx context.Context, _ uuid.UUID, team, id uuid.UUID) (Access, error) {
		return store.SyncAccess(ctx, team, id)
	}
	var failure error
	for _, target := range targets {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		access, err := load(ctx, uuid.Nil, target.TeamID, target.ProjectID)
		clear(access.Secret)
		if err == nil {
			err = s.synchronize(ctx, uuid.Nil, access.Project, load)
		}
		if err != nil {
			failure = err
		}
	}
	return failure
}
