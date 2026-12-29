package persistence

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/repobrowse"
	"rock/internal/controlplane/team"
)

type GitSnapshot struct {
	ID         uuid.UUID `json:"id" gorm:"type:char(36);primaryKey"`
	Branch     string    `json:"branch" gorm:"uniqueIndex:uk_git_snapshot_source"`
	Commit     string    `json:"commit" gorm:"column:commit_sha;uniqueIndex:uk_git_snapshot_source"`
	TreeDigest string    `json:"tree_digest"`
	CreatedAt  time.Time `json:"created_at"`
	FileCount  int       `json:"file_count"`
	Size       int64     `json:"size"`
}

type gitSnapshotRow struct {
	GitSnapshot
	TeamID         string `gorm:"uniqueIndex:uk_git_snapshot_source"`
	ProjectID      string `gorm:"uniqueIndex:uk_git_snapshot_source"`
	RepositoryHash []byte `gorm:"uniqueIndex:uk_git_snapshot_source"`
	ArchiveHash    []byte
	ManifestHash   []byte
	CreatedBy      string
}

func (gitSnapshotRow) TableName() string { return "git_snapshots" }

func MigrateGitSnapshotsForTest(db *gorm.DB) error {
	return db.AutoMigrate(&gitSnapshotRow{})
}

func gitSnapshotScope(db *gorm.DB, p project.Project) *gorm.DB {
	hash := sha256.Sum256([]byte(p.RepositoryURL))
	return db.Where("team_id = ? AND project_id = ? AND repository_hash = ?", p.TeamID.String(), p.ID.String(), hash[:])
}

// Reads receive a caller-authorized project, never a path or repository from the client.
func checkSnapshotProject(db *gorm.DB, p project.Project) error {
	if p.SourceKind() != project.SourceGit || p.Status != project.StatusActive || p.RepositoryURL == "" || p.ID == uuid.Nil || p.TeamID == uuid.Nil {
		return repobrowse.ErrDenied
	}
	var row projectRow
	err := db.Joins("JOIN teams ON teams.id = projects.team_id").
		Where("projects.id = ? AND projects.team_id = ? AND projects.status = 'active'", p.ID.String(), p.TeamID.String()).
		Where("teams.status = 'active' AND teams.deleted_at IS NULL AND teams.platform_marker IS NULL").Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return repobrowse.ErrNotFound
	}
	if err != nil {
		return err
	}
	current, err := mapProject(row)
	if err != nil || current.SourceKind() != project.SourceGit || current.RepositoryURL != p.RepositoryURL {
		return repobrowse.ErrDenied
	}
	return nil
}

func checkSnapshotImport(db *gorm.DB, p project.Project, user uuid.UUID) error {
	if err := checkSnapshotProject(db, p); err != nil {
		return err
	}
	var m membershipRow
	err := effectiveMembershipQuery(db, user, time.Now().UTC()).Where("team_memberships.team_id = ?", p.TeamID.String()).Take(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && !team.Role(m.Role).CanDevelop()) {
		return repobrowse.ErrDenied
	}
	return err
}

func (r *Repository) GitSnapshots(ctx context.Context, p project.Project) ([]GitSnapshot, error) {
	db := r.db.WithContext(ctx)
	if err := checkSnapshotProject(db, p); err != nil {
		return nil, err
	}
	var items []GitSnapshot
	err := gitSnapshotScope(db, p).Model(&gitSnapshotRow{}).Order("created_at DESC, id DESC").Limit(100).Find(&items).Error
	return items, err
}

func (r *Repository) OpenGitSnapshot(ctx context.Context, p project.Project, id uuid.UUID) (GitSnapshot, *os.File, error) {
	db := r.db.WithContext(ctx)
	if err := checkSnapshotProject(db, p); err != nil {
		return GitSnapshot{}, nil, err
	}
	var row gitSnapshotRow
	err := gitSnapshotScope(db, p).Where("id = ?", id.String()).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return GitSnapshot{}, nil, repobrowse.ErrNotFound
	}
	if err != nil {
		return GitSnapshot{}, nil, err
	}
	f, err := r.openSnapshot(ctx, row)
	if err != nil {
		return GitSnapshot{}, nil, err
	}
	return row.GitSnapshot, f, nil
}

// Avoid redundant exports in one process. Waiters still recheck their own
// permissions and pinned digest, and never inherit another caller's result.
var gitImports sync.Map
var gitTreeDigest = regexp.MustCompile("^sha256:[0-9a-f]{64}$")

// A commit fixes exactly one tree. A supplied digest is a precondition, never
// part of a cache miss that would permit replacing an existing snapshot.
func (r *Repository) EnsureGitSnapshot(ctx context.Context, p project.Project, branch, commit, tree string, user uuid.UUID, export func(io.Writer) (repobrowse.SourceTree, error)) (GitSnapshot, error) {
	if user == uuid.Nil || (tree != "" && !gitTreeDigest.MatchString(tree)) ||
		branch == "" || len(branch) > 255 || !utf8.ValidString(branch) ||
		plumbing.NewBranchReferenceName(branch).Validate() != nil || !plumbing.IsHash(commit) || commit != strings.ToLower(commit) {
		return GitSnapshot{}, repobrowse.ErrInvalid
	}
	key := p.ID.String() + ":" + branch + ":" + commit
	done := make(chan struct{})
	for {
		active, loaded := gitImports.LoadOrStore(key, done)
		if !loaded {
			break
		}
		select {
		case <-ctx.Done():
			return GitSnapshot{}, ctx.Err()
		case <-active.(chan struct{}):
		}
	}
	defer close(done)
	defer gitImports.Delete(key)
	db := r.db.WithContext(ctx)
	if err := checkSnapshotImport(db, p, user); err != nil {
		return GitSnapshot{}, err
	}
	lookup := func(db *gorm.DB) (gitSnapshotRow, error) {
		var row gitSnapshotRow
		err := gitSnapshotScope(db, p).Where("branch = ? AND commit_sha = ?", branch, commit).Take(&row).Error
		return row, err
	}
	reuse := func(row gitSnapshotRow) (GitSnapshot, error) {
		if tree != "" && tree != row.TreeDigest {
			return GitSnapshot{}, repobrowse.ErrInvalid
		}
		f, err := r.openSnapshot(ctx, row)
		if err != nil {
			return GitSnapshot{}, err
		}
		defer f.Close()
		if err := checkSnapshotImport(db, p, user); err != nil {
			return GitSnapshot{}, err
		}
		return row.GitSnapshot, nil
	}
	existing, err := lookup(db)
	if err == nil {
		return reuse(existing)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return GitSnapshot{}, err
	}
	if export == nil {
		return GitSnapshot{}, repobrowse.ErrInvalid
	}
	root, err := gitSnapshotRoot()
	if err != nil {
		return GitSnapshot{}, err
	}
	defer root.Close()
	hash := sha256.Sum256([]byte(p.RepositoryURL))
	row := gitSnapshotRow{
		GitSnapshot: GitSnapshot{ID: uuid.New(), Branch: branch, Commit: commit, TreeDigest: tree},
		TeamID:      p.TeamID.String(), ProjectID: p.ID.String(), RepositoryHash: hash[:], CreatedBy: user.String(),
	}
	stage := ".tmp-" + row.ID.String()
	if err := root.Mkdir(stage, 0700); err != nil {
		return GitSnapshot{}, err
	}
	defer root.RemoveAll(stage)
	if err := row.stage(ctx, root, stage, export); err != nil {
		return GitSnapshot{}, err
	}
	// Keep remote I/O outside the transaction. Each attempt owns a unique
	// prefix; only a committed row makes it visible. An ambiguous commit
	// must not trigger deletion of possibly referenced objects.
	if r.SnapshotObjects != nil {
		if err := r.uploadSnapshot(ctx, row, root, stage); err != nil {
			return GitSnapshot{}, err
		}
	}
	var winner gitSnapshotRow
	err = db.Transaction(func(tx *gorm.DB) error {
		locked := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Session(&gorm.Session{})
		if err := checkSnapshotImport(locked, p, user); err != nil {
			return err
		}
		if p.RepositoryCredentialID != nil {
			if _, err := NewRepository(locked).FindUsableProjectGitCredential(ctx, p.TeamID, *p.RepositoryCredentialID, p.RepositoryURL, time.Now().UTC()); err != nil {
				return repobrowse.ErrCredential
			}
		}
		var err error
		winner, err = lookup(tx)
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		row.CreatedAt = time.Now().UTC().Truncate(time.Microsecond)
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		if r.SnapshotObjects != nil {
			return nil
		}
		if err := root.Rename(stage, row.ID.String()); err != nil {
			return err
		}
		return syncSnapshotDir(root)
	})
	if err != nil {
		return GitSnapshot{}, err
	}
	if winner.ID != uuid.Nil {
		if winner.TreeDigest != row.TreeDigest {
			return GitSnapshot{}, repobrowse.ErrInvalid
		}
		return reuse(winner)
	}
	return row.GitSnapshot, nil
}
