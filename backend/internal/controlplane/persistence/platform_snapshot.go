package persistence

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	oci "rock/internal/controlplane/platformartifact"
	"rock/internal/controlplane/task"
)

const registrySyncPeriod = 3 * time.Minute

type platformRegistryImage struct {
	RegistryKey string `gorm:"primaryKey"`
	Repository  string `gorm:"primaryKey"`
	Tags        []byte
}

func (platformRegistryImage) TableName() string { return "platform_registry_images" }

type RegistryImage struct {
	Repository    string   `json:"repository"`
	Tags          []string `json:"tags"`
	Pending       bool     `json:"pending,omitempty"`
	ArtifactCount *int     `json:"artifact_count,omitempty"`
}

// Generic OCI snapshots store a JSON tag array. Harbor additionally supplies a
// repository revision, so unchanged paths do not need a new per-image request.
type harborTags struct {
	Revision      string   `json:"revision"`
	Tags          []string `json:"tags"`
	Pending       bool     `json:"pending,omitempty"`
	ArtifactCount *int     `json:"artifact_count,omitempty"`
}

func (image platformRegistryImage) cachedTags() (harborTags, error) {
	var data harborTags
	if len(image.Tags) > 0 && image.Tags[0] == '[' {
		err := json.Unmarshal(image.Tags, &data.Tags)
		return data, err
	}
	err := json.Unmarshal(image.Tags, &data)
	return data, err
}

type RegistrySnapshot struct {
	Items     []RegistryImage `json:"items"`
	SyncedAt  *time.Time      `json:"synced_at,omitempty"`
	Syncing   bool            `json:"syncing"`
	SyncError string          `json:"sync_error,omitempty"`
}

func (s *ProjectCIStore) PlatformRegistrySnapshot(ctx context.Context, teamID, key string) (RegistrySnapshot, error) {
	out := RegistrySnapshot{Items: []RegistryImage{}}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var prefixes []string
		if teamID != "" {
			if err := tx.Model(&platformGrant{}).Where("registry_key=? AND team_id=?", key, teamID).Pluck("namespace", &prefixes).Error; err != nil {
				return err
			}
			if len(prefixes) == 0 {
				return gorm.ErrRecordNotFound
			}
		}
		var reg platformRegistry
		if err := tx.Select("synced_at", "sync_error", "sync_due_at", "sync_until").Where("registry_key=?", key).Take(&reg).Error; err != nil {
			return err
		}
		out.SyncedAt, out.SyncError = reg.SyncedAt, reg.SyncError
		out.Syncing = reg.SyncUntil != nil || reg.SyncDueAt == nil || !reg.SyncDueAt.After(time.Now())
		if reg.SyncedAt == nil {
			return nil
		}
		var images []platformRegistryImage
		if err := tx.Where("registry_key=?", key).Order("repository").Find(&images).Error; err != nil {
			return err
		}
		for _, image := range images {
			visible := teamID == ""
			for _, prefix := range prefixes {
				if strings.HasPrefix(image.Repository, prefix+"/") {
					visible = true
					break
				}
			}
			if visible {
				data, err := image.cachedTags()
				if err != nil {
					return err
				}
				if len(data.Tags) == 0 && !data.Pending {
					continue
				}
				out.Items = append(out.Items, RegistryImage{
					Repository: image.Repository, Tags: data.Tags, Pending: data.Pending, ArtifactCount: data.ArtifactCount,
				})
			}
		}
		return nil
	})
	return out, err
}

// NULL due time requests an immediate run. A pending or active request coalesces.
func (s *ProjectCIStore) RequestRegistrySync(ctx context.Context, key string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var r platformRegistry
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("registry_key=?", key).Take(&r).Error; err != nil {
			return err
		}
		if r.SyncDueAt == nil || r.SyncUntil != nil {
			return nil
		}
		return tx.Model(&r).Update("sync_due_at", nil).Error
	})
}

func (s *ProjectCIStore) claimRegistrySync(ctx context.Context, now time.Time) (platformRegistry, error) {
	var r platformRegistry
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("(sync_until IS NULL OR sync_until<=?) AND (sync_due_at IS NULL OR sync_due_at<=?)", now, now).
			Order("sync_due_at,registry_key").Limit(1).Find(&r)
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		r.SyncToken = uuid.NewString()
		until := now.Add(registrySyncPeriod)
		return tx.Model(&r).Updates(map[string]any{"sync_token": r.SyncToken, "sync_until": until, "sync_due_at": until}).Error
	})
	return r, err
}

func fetchHarbor(ctx context.Context, r platformRegistry, access oci.Access, previous map[string][]byte) ([]platformRegistryImage, error) {
	repos, err := access.HarborRepositories(ctx, r.SyncNamespaces)
	if err != nil {
		return nil, err
	}
	images := make([]platformRegistryImage, 0, len(repos))
	seen := map[string]bool{}
	var pending []int
	for _, repo := range repos {
		if seen[repo.Name] {
			continue
		}
		if !oci.ValidPath(repo.Name) || len(repo.Name) > 255 {
			continue
		}
		seen[repo.Name] = true
		image := platformRegistryImage{RegistryKey: r.Key, Repository: repo.Name, Tags: previous[repo.Name]}
		data := harborTags{Tags: []string{}}
		if len(image.Tags) > 0 {
			data, err = image.cachedTags()
			if err != nil {
				return nil, err
			}
		}
		changed := data.Revision != repo.Revision() || data.Pending
		if changed {
			data.Revision = repo.Revision()
			data.Pending = repo.Count > 0
			if data.Pending {
				pending = append(pending, len(images))
			} else {
				data.Tags = []string{}
			}
		}
		if changed {
			// Harbor repository counts cover all artifact kinds.
			data.ArtifactCount = nil
			image.Tags, err = json.Marshal(data)
			if err != nil {
				return nil, err
			}
		}
		images = append(images, image)
	}
	// Keep catalogue discovery responsive even on registries with many
	// thousands of paths. Complete the remaining tags in subsequent batches.
	hot, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var jobs errgroup.Group
	jobs.SetLimit(2)
	for _, i := range pending[:min(100, len(pending))] {
		jobs.Go(func() error {
			tags, err := access.HarborTags(hot, images[i].Repository, r.Category)
			if err != nil {
				return nil
			}
			data, err := images[i].cachedTags()
			if err != nil {
				return err
			}
			data.Pending, data.Tags = false, tags
			images[i].Tags, err = json.Marshal(data)
			return err
		})
	}
	if err := jobs.Wait(); err != nil {
		return nil, err
	}
	return images, ctx.Err()
}

func (s *ProjectCIStore) fetchRegistryImages(ctx context.Context, r platformRegistry, previous map[string][]byte) ([]platformRegistryImage, error) {
	access, err := s.platformAccess(r)
	if err != nil {
		return nil, err
	}
	defer clear(access.Password)
	harbor, err := access.IsHarbor(ctx)
	if err != nil {
		return nil, err
	}
	if harbor {
		return fetchHarbor(ctx, r, access, previous)
	}
	repos, err := oci.Catalog(ctx, access, "")
	if err != nil {
		return nil, err
	}
	// OCI Distribution has no project listing endpoint. Filter the names
	// before requesting tags so unrelated repositories are never inspected.
	if len(r.SyncNamespaces) > 0 {
		repos = slices.DeleteFunc(repos, func(repo string) bool {
			ns, _, ok := strings.Cut(repo, "/")
			return !ok || !slices.Contains(r.SyncNamespaces, ns)
		})
	}
	images := make([]platformRegistryImage, len(repos))
	group, work := errgroup.WithContext(ctx)
	group.SetLimit(2)
	for i, repo := range repos {
		if work.Err() != nil {
			break
		}
		group.Go(func() error {
			tags, err := oci.Catalog(work, access, repo)
			if err != nil {
				return err
			}
			tags, err = access.TagsOfKind(work, repo, r.Category, tags)
			if err != nil {
				return err
			}
			raw, err := json.Marshal(tags)
			if err != nil {
				return err
			}
			images[i] = platformRegistryImage{RegistryKey: r.Key, Repository: repo, Tags: raw}
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	return images, ctx.Err()
}

// The token fences an expired run, credential rotation and delete/re-create.
// Replace the complete snapshot in one transaction, never on partial failure.
func (s *ProjectCIStore) syncRegistry(ctx context.Context, r platformRegistry) error {
	work, cancel := context.WithTimeout(ctx, registrySyncPeriod-15*time.Second)
	defer cancel()
	if r.CheckedAt == nil {
		_, _ = s.CheckPlatformRegistry(work, r.Key)
	}
	var existing []platformRegistryImage
	if err := s.db.WithContext(work).Where("registry_key=?", r.Key).Find(&existing).Error; err != nil {
		return err
	}
	previous := make(map[string][]byte, len(existing))
	for _, image := range existing {
		previous[image.Repository] = image.Tags
	}
	images, fetchErr := s.fetchRegistryImages(work, r, previous)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		changes := map[string]any{"sync_token": "", "sync_until": nil, "sync_error": ""}
		if fetchErr == nil {
			changes["synced_at"] = time.Now().UTC()
		} else {
			changes["sync_error"] = "OCI_READ_FAILED"
		}
		res := tx.Model(&platformRegistry{}).Where("registry_key=? AND sync_token=?", r.Key, r.SyncToken).Updates(changes)
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		if fetchErr != nil {
			return nil
		}
		var changed []platformRegistryImage
		for _, image := range images {
			if !bytes.Equal(previous[image.Repository], image.Tags) {
				changed = append(changed, image)
			}
			delete(previous, image.Repository)
		}
		if len(previous) > 0 {
			removed := make([]string, 0, len(previous))
			for name := range previous {
				removed = append(removed, name)
			}
			if err := tx.Where("registry_key=? AND repository IN ?", r.Key, removed).Delete(&platformRegistryImage{}).Error; err != nil {
				return err
			}
		}
		if len(changed) == 0 {
			return nil
		}
		return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "registry_key"}, {Name: "repository"}}, DoUpdates: clause.AssignmentColumns([]string{"tags"})}).CreateInBatches(changed, 100).Error
	})
}

// Fill older Harbor tags between catalogue scans, at most ten requests per
// second. A new sync or a changed credential invalidates this pass.
func (s *ProjectCIStore) fillHarborTags(ctx context.Context, r platformRegistry) error {
	db := s.db.WithContext(ctx)
	var reg platformRegistry
	if err := db.Where("registry_key=? AND version=?", r.Key, r.Version).Take(&reg).Error; err != nil {
		return err
	}
	if reg.SyncedAt == nil || reg.SyncError != "" || reg.SyncDueAt == nil {
		return nil
	}
	var pending []platformRegistryImage
	if err := db.Where("registry_key=? AND tags LIKE ?", r.Key, `%"pending":true%`).Order("repository").Find(&pending).Error; err != nil || len(pending) == 0 {
		return err
	}
	access, err := s.platformAccess(reg)
	if err != nil {
		return err
	}
	defer clear(access.Password)
	work, cancel := context.WithDeadline(ctx, *reg.SyncDueAt)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for i, image := range pending {
		select {
		case <-work.Done():
			return nil
		case <-tick.C:
		}
		if i%10 == 0 {
			var count int64
			if err := db.Model(&platformRegistry{}).Where("registry_key=? AND version=? AND synced_at=? AND sync_due_at=? AND sync_token=''", r.Key, r.Version, reg.SyncedAt, reg.SyncDueAt).Count(&count).Error; err != nil || count == 0 {
				return err
			}
		}
		data, err := image.cachedTags()
		if err != nil {
			return err
		}
		tags, err := access.HarborTags(work, image.Repository, r.Category)
		if err != nil {
			continue
		}
		data.Pending, data.Tags = false, tags
		raw, err := json.Marshal(data)
		if err != nil {
			return err
		}
		if err := db.Model(&image).Where("tags=?", image.Tags).Update("tags", raw).Error; err != nil {
			return err
		}
	}
	return nil
}

func (s *ProjectCIStore) RunRegistrySync(ctx context.Context, report task.Report) {
	var workers sync.WaitGroup
	defer workers.Wait()
	slots := make(chan struct{}, 2)
	backfill := make(chan struct{}, 1)
	task.Poll(ctx, 2*time.Second, 1, func(ctx context.Context) error {
		for len(slots) < cap(slots) {
			r, err := s.claimRegistrySync(ctx, time.Now().UTC())
			if err != nil || r.Key == "" {
				return err
			}
			slots <- struct{}{}
			workers.Go(func() {
				err := s.syncRegistry(ctx, r)
				<-slots
				if err == nil {
					select {
					case backfill <- struct{}{}:
						defer func() { <-backfill }()
						err = s.fillHarborTags(ctx, r)
					default:
					}
				}
				if err != nil && !errors.Is(err, context.Canceled) {
					report(time.Now().Add(2*time.Second), err)
				}
			})
		}
		return nil
	}, report)
}
