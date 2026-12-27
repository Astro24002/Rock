package persistence

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	oci "rock/internal/controlplane/platformartifact"
	"rock/internal/controlplane/task"
)

type platformCopy struct {
	oci.CopyTask                                    `gorm:"embedded"`
	RequestKeyHash                                  string `gorm:"uniqueIndex"`
	SourceRegistryKey, SourceGrantID, TargetGrantID string
	SourceVersion, TargetVersion                    int
	ActiveTarget                                    *string `gorm:"uniqueIndex"`
	LeaseUntil                                      *time.Time
}

func (platformCopy) TableName() string { return "platform_image_copies" }

type CopyInput struct {
	Source    string `json:"source"`
	Target    string `json:"target"`
	Overwrite bool   `json:"overwrite"`
}

func (s *ProjectCIStore) PlatformCopy(ctx context.Context, teamID, id string) (oci.CopyTask, error) {
	var row platformCopy
	err := s.db.WithContext(ctx).Where("id=? AND team_id=?", id, teamID).Take(&row).Error
	return row.CopyTask, err
}

// Bind a task to the exact grants and registry versions. Re-granting the same
// namespace must not revive tasks queued before an administrator revoked it.
func copyEndpoint(db *gorm.DB, teamID, image string, write bool, grantID string) (platformRegistry, platformGrant, error) {
	var r platformRegistry
	var g platformGrant
	host, repository, err := oci.Parse(image, write)
	if err != nil {
		return r, g, ErrOCIInvalid
	}
	if err = db.Where("category='image' AND endpoint IN ?", []string{"https://" + host, "http://" + host}).Take(&r).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			err = ErrOCIDenied
		}
		return r, g, err
	}
	q := db.Where("team_id=? AND registry_key=?", teamID, r.Key)
	if grantID != "" {
		q = q.Where("id=?", grantID)
	}
	var grants []platformGrant
	if err = q.Order("length(namespace) DESC").Find(&grants).Error; err != nil {
		return r, g, err
	}
	for _, candidate := range grants {
		if strings.HasPrefix(repository, candidate.Namespace+"/") {
			return r, candidate, nil
		}
	}
	return r, g, ErrOCIDenied
}

func (r *platformCopy) authorize(ctx context.Context, db *gorm.DB) (platformRegistry, platformRegistry, error) {
	var source, target platformRegistry
	actor, e1 := uuid.Parse(r.ActorID)
	teamID, e2 := uuid.Parse(r.TeamID)
	if e1 != nil || e2 != nil {
		return source, target, ErrOCIDenied
	}
	member, err := NewRepository(db).FindEffectiveMembership(ctx, actor, teamID, time.Now().UTC())
	if err != nil || !member.Membership.Role.CanDevelop() {
		return source, target, ErrOCIDenied
	}
	source, sg, err := copyEndpoint(db, r.TeamID, r.Source, false, r.SourceGrantID)
	if err != nil {
		return source, target, err
	}
	target, tg, err := copyEndpoint(db, r.TeamID, r.Target, true, r.TargetGrantID)
	if err != nil {
		return source, target, err
	}
	if r.SourceGrantID == "" {
		r.SourceGrantID, r.TargetGrantID = sg.ID, tg.ID
		r.SourceRegistryKey, r.TargetRegistryKey = source.Key, target.Key
		r.SourceVersion, r.TargetVersion = source.Version, target.Version
	} else if r.SourceVersion != source.Version || r.TargetVersion != target.Version || source.Key != r.SourceRegistryKey || target.Key != r.TargetRegistryKey {
		return source, target, ErrOCIDenied
	}
	return source, target, nil
}

func (s *ProjectCIStore) QueuePlatformCopy(ctx context.Context, teamID, actor, key, retry string, in CopyInput) (oci.CopyTask, error) {
	var row platformCopy
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(teamID+"\x00"+actor+"\x00"+key)))
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if retry != "" {
			var prior platformCopy
			if err := tx.Where("team_id=? AND id=?", teamID, retry).Take(&prior).Error; err != nil {
				return err
			}
			if prior.Status != "failed" && prior.Status != "cancelled" {
				return ErrOCIConflict
			}
			in = CopyInput{prior.Source, prior.Target, prior.Overwrite}
			row.SourceDigest = prior.SourceDigest
		}
		var existing platformCopy
		err := tx.Where("request_key_hash=?", hash).Take(&existing).Error
		if err == nil {
			if existing.Source != in.Source || existing.Target != in.Target || existing.Overwrite != in.Overwrite || existing.RetryOf != retry {
				return ErrOCIConflict
			}
			row = existing
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if key == "" || in.Source == in.Target {
			return ErrOCIInvalid
		}
		row.ID, row.TeamID, row.ActorID = uuid.NewString(), teamID, actor
		row.Source, row.Target, row.Overwrite = in.Source, in.Target, in.Overwrite
		row.Status, row.RequestKeyHash, row.RetryOf = "queued", hash, retry
		if _, _, err := row.authorize(ctx, tx); err != nil {
			return err
		}
		// NULL releases this unique constraint once the task reaches a terminal state.
		target := fmt.Sprintf("%x", sha256.Sum256([]byte(in.Target)))
		row.ActiveTarget = &target
		return tx.Create(&row).Error
	})
	return row.CopyTask, registryWriteError(err)
}

func (s *ProjectCIStore) CancelPlatformCopy(ctx context.Context, teamID, id string) (oci.CopyTask, error) {
	var row platformCopy
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND team_id=?", id, teamID).Take(&row).Error; err != nil {
			return err
		}
		switch row.Status {
		case "queued":
			now := time.Now().UTC()
			row.Status, row.FinishedAt, row.ActiveTarget = "cancelled", &now, nil
		case "running":
			row.Status = "cancelling"
		case "cancelling", "cancelled":
			return nil
		default:
			return ErrOCIConflict
		}
		return tx.Save(&row).Error
	})
	return row.CopyTask, err
}

const copyLease = time.Minute

func (s *ProjectCIStore) claimCopy(ctx context.Context, now time.Time) (platformCopy, error) {
	var row platformCopy
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Do not blindly replay a transfer interrupted after the registry accepted a write.
		expired := tx.Model(&platformCopy{}).Where("status IN ? AND lease_until < ?", []string{"running", "cancelling"}, now).
			Updates(map[string]any{"status": "failed", "error_code": "INTERRUPTED", "finished_at": now, "active_target": nil, "lease_until": nil})
		if expired.Error != nil {
			return expired.Error
		}
		res := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("status='queued'").Order("created_at,id").Limit(1).Find(&row)
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		until := now.Add(copyLease)
		row.Status, row.StartedAt, row.LeaseUntil = "running", &now, &until
		return tx.Save(&row).Error
	})
	return row, err
}

func (s *ProjectCIStore) guardCopy(ctx context.Context, row platformCopy, changes map[string]any) error {
	db := s.db.WithContext(ctx)
	if _, _, err := row.authorize(ctx, db); err != nil {
		return err
	}
	now := time.Now().UTC()
	changes["lease_until"] = now.Add(copyLease)
	res := db.Model(&platformCopy{}).Where("id=? AND status='running' AND lease_until>?", row.ID, now).Updates(changes)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return context.Canceled
	}
	return nil
}

func (s *ProjectCIStore) transfer(ctx context.Context, row platformCopy) (oci.CopyResult, error) {
	from, to, err := row.authorize(ctx, s.db.WithContext(ctx))
	if err != nil {
		return oci.CopyResult{}, err
	}
	src, err := s.platformAccess(from)
	if err != nil {
		return oci.CopyResult{}, err
	}
	defer clear(src.Password)
	dst, err := s.platformAccess(to)
	if err != nil {
		return oci.CopyResult{}, err
	}
	defer clear(dst.Password)
	return oci.Copy(ctx, src, dst, row.Source, row.Target, row.SourceDigest, row.Overwrite, func(source, previous string) error {
		return s.guardCopy(ctx, row, map[string]any{"source_digest": source, "previous_digest": previous})
	})
}

func (s *ProjectCIStore) finishCopy(ctx context.Context, row platformCopy, result oci.CopyResult, runErr error) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current platformCopy
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=?", row.ID).Take(&current).Error; err != nil {
			return err
		}
		if current.Status != "running" && current.Status != "cancelling" {
			return nil
		}
		now := time.Now().UTC()
		current.ActiveTarget, current.LeaseUntil, current.FinishedAt = nil, nil, &now
		current.Digest, current.Size = result.Digest, result.Size
		cancelling := current.Status == "cancelling"
		current.Status = "succeeded"
		outcome := "succeeded"
		if runErr != nil {
			current.Status, current.ErrorCode, outcome = "failed", oci.SafeError(runErr), "failed"
			switch {
			case cancelling:
				current.Status, current.ErrorCode = "cancelled", ""
			case errors.Is(runErr, ErrOCIDenied):
				current.ErrorCode = "AUTHORIZATION_CHANGED"
			case errors.Is(runErr, context.Canceled):
				current.ErrorCode = "INTERRUPTED"
			}
		}
		if err := tx.Save(&current).Error; err != nil {
			return err
		}
		return NewRepository(tx).AppendPlatformAudit(ctx, PlatformAuditWrite{ActorID: uuid.MustParse(row.ActorID), TeamID: uuid.MustParse(row.TeamID), TargetID: uuid.MustParse(row.ID), Action: "platform_registry.copy." + current.Status, Result: outcome})
	})
}

// A single foreground transfer per server keeps bandwidth and memory bounded.
// Its supervisor renews the DB lease and cancels work when authorization changes.
func (s *ProjectCIStore) RunPlatformCopies(ctx context.Context, report task.Report) {
	task.Poll(ctx, 2*time.Second, 1, func(ctx context.Context) error {
		row, err := s.claimCopy(ctx, time.Now().UTC())
		if err != nil || row.ID == "" {
			return err
		}
		work, cancel := context.WithTimeout(ctx, 2*time.Hour)
		defer cancel()
		done := make(chan struct{})
		var result oci.CopyResult
		var runErr error
		go func() { defer close(done); result, runErr = s.transfer(work, row) }()
		tick := time.NewTicker(3 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-done:
			case <-tick.C:
				check, stop := context.WithTimeout(work, 5*time.Second)
				err = s.guardCopy(check, row, map[string]any{})
				stop()
				if err == nil {
					report(time.Now().Add(3*time.Second), nil)
					continue
				}
				cancel()
				<-done
				if runErr != nil {
					runErr = err
				}
			}
			finish, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer stop()
			return s.finishCopy(finish, row, result, runErr)
		}
	}, report)
}
