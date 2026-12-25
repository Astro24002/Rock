package persistence

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/team"
)

type discoveryReceipt struct {
	TeamID                        uuid.UUID `gorm:"primaryKey"`
	ActorID                       uuid.UUID `gorm:"primaryKey"`
	KeyHash                       string    `gorm:"primaryKey"`
	Action, RequestHash           string
	ImportID                      uuid.UUID
	HandoverID                    *uuid.UUID
	MembershipID                  uuid.UUID
	ApplicationID                 uuid.UUID
	TargetID                      uuid.UUID
	TargetVersion                 int
	ClusterUID, NamespaceUID, UID uuid.UUID
	CreatedAt                     time.Time
}

func (discoveryReceipt) TableName() string { return "discovery_receipts" }

func (r discoveryReceipt) record(tx *gorm.DB, item delivery.DiscoveryImport) error {
	r.ImportID, r.ApplicationID = item.ID, item.ApplicationID
	r.TargetID, r.TargetVersion = item.TargetID, item.TargetVersion
	r.ClusterUID, r.NamespaceUID, r.UID = item.ClusterUID, item.NamespaceUID, item.UID
	return tx.Create(&r).Error
}

// Lock the effective grant (including the team row) only for short DB work. In
// particular, concurrent requests must see a committed receipt before inserting.
func (s *ProjectCIStore) discoveryTx(ctx context.Context, a delivery.DiscoveryActor, fn func(*gorm.DB, int) error) error {
	if a.TeamID == uuid.Nil || a.UserID == uuid.Nil || a.MembershipID == uuid.Nil {
		return delivery.ErrProtected
	}
	for attempt := 0; ; attempt++ {
		err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var m membershipRow
			err := effectiveMembershipQuery(tx, a.UserID, time.Now().UTC()).Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("team_memberships.team_id=? AND team_memberships.id=?", a.TeamID, a.MembershipID).Take(&m).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if err != nil || !team.Role(m.Role).Has(team.RoleAdmin) || m.ExpiresAt != nil && !m.ExpiresAt.After(time.Now()) {
				return delivery.ErrProtected
			}
			return fn(tx, m.Version)
		})
		if !isRetryableTransactionError(err) || attempt >= 5 {
			return err
		}
		time.Sleep(time.Duration(attempt+1) * 5 * time.Millisecond)
	}
}

func discoveryTarget(tx *gorm.DB, tid, id uuid.UUID, version int) (credential.DeploymentTarget, error) {
	var t credential.DeploymentTarget
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("team_id=? AND id=? AND kind='kubernetes'", tid, id).Take(&t).Error
	if err == nil && version != 0 && t.Version != version {
		return t, delivery.ErrConflict
	}
	return t, err
}

func (s *ProjectCIStore) PreviewDiscovery(ctx context.Context, a delivery.DiscoveryActor, id uuid.UUID) (delivery.DiscoveryPreview, error) {
	var target credential.DeploymentTarget
	var version int
	err := s.discoveryTx(ctx, a, func(tx *gorm.DB, v int) error {
		version = v
		var err error
		target, err = discoveryTarget(tx, a.TeamID, id, 0)
		return err
	})
	if err != nil {
		return delivery.DiscoveryPreview{}, err
	}
	p, err := delivery.Discover(ctx, s.vault, s.resolveKubeTarget, target, a, version)
	if err != nil {
		return delivery.DiscoveryPreview{}, err
	}
	err = s.discoveryTx(ctx, a, func(tx *gorm.DB, v int) error {
		if v != version {
			return delivery.ErrProtected
		}
		_, err := discoveryTarget(tx, a.TeamID, id, target.Version)
		return err
	})
	if err != nil {
		return delivery.DiscoveryPreview{}, err
	}
	return p, nil
}

const discoveryTeamLimit = 100

func (s *ProjectCIStore) ListDiscoveryImports(ctx context.Context, a delivery.DiscoveryActor) ([]delivery.DiscoveryImport, error) {
	items := []delivery.DiscoveryImport{}
	err := s.discoveryTx(ctx, a, func(tx *gorm.DB, _ int) error {
		if err := tx.Where("team_id=?", a.TeamID).Order("created_at DESC, id").Limit(discoveryTeamLimit).Find(&items).Error; err != nil {
			return err
		}
		return attachHandovers(tx, a.TeamID, items)
	})
	if err != nil {
		return nil, err
	}
	return items, nil
}

func (r *discoveryReceipt) replay(tx *gorm.DB, result *delivery.DiscoveryImport) (bool, error) {
	var old discoveryReceipt
	q := tx.Where("team_id=? AND actor_id=? AND key_hash=?", r.TeamID, r.ActorID, r.KeyHash).Limit(1).Find(&old)
	if q.Error != nil || q.RowsAffected == 0 {
		return false, q.Error
	}
	if old.Action != r.Action || old.RequestHash != r.RequestHash {
		return false, delivery.ErrConflict
	}
	r.HandoverID = old.HandoverID
	if r.Action == "import" {
		// GORM would add the primary key of a rolled-back insert in result to the query.
		var committed delivery.DiscoveryImport
		err := tx.Where("team_id=? AND id=?", r.TeamID, old.ImportID).Take(&committed).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, delivery.ErrConflict
		}
		if err != nil {
			return false, err
		}
		*result = committed
	}
	return true, nil
}

func discoveryApplication(tx *gorm.DB, tid, id uuid.UUID) error {
	var app appRow
	return tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("team_id=? AND id=? AND archived=?", tid, id, false).Take(&app).Error
}

func (s *ProjectCIStore) ImportDiscovery(ctx context.Context, a delivery.DiscoveryActor, key string, in delivery.DiscoveryRequest) (delivery.DiscoveryImport, error) {
	var result delivery.DiscoveryImport
	if !in.Valid() || key == "" {
		return result, delivery.ErrInvalid
	}
	r := discoveryReceipt{TeamID: a.TeamID, ActorID: a.UserID, MembershipID: a.MembershipID, KeyHash: delivery.Hash(key), Action: "import", RequestHash: delivery.Hash(in)}
	var target credential.DeploymentTarget
	var version int
	var replay bool
	// Repeat the same checks after network I/O, under the locks used for commit.
	check := func(tx *gorm.DB, v int) error {
		if version != 0 && version != v {
			return delivery.ErrProtected
		}
		version = v
		var err error
		replay, err = r.replay(tx, &result)
		if err != nil || replay {
			return err
		}
		target, err = discoveryTarget(tx, a.TeamID, in.TargetID, in.TargetVersion)
		if err != nil {
			return err
		}
		return discoveryApplication(tx, a.TeamID, in.ApplicationID)
	}
	if err := s.discoveryTx(ctx, a, check); err != nil || replay {
		return result, err
	}
	p, err := delivery.Discover(ctx, s.vault, s.resolveKubeTarget, target, a, version)
	if err != nil {
		return result, err
	}
	var selected delivery.DiscoveredDeployment
	for _, d := range p.Deployments {
		if d.UID == in.UID && d.Name == in.Name && d.PreviewHash == in.PreviewHash {
			selected = d
			break
		}
	}
	if selected.UID == uuid.Nil {
		return result, delivery.ErrConflict
	}
	selected.PreviewHash = ""
	err = s.discoveryTx(ctx, a, func(tx *gorm.DB, v int) error {
		if err := check(tx, v); err != nil || replay {
			return err
		}
		var count int64
		if err := tx.Model(&delivery.DiscoveryImport{}).Where("team_id=?", a.TeamID).Count(&count).Error; err != nil {
			return err
		}
		if count >= discoveryTeamLimit {
			return delivery.ErrConflict
		}
		result = delivery.DiscoveryImport{ID: uuid.New(), TeamID: a.TeamID, ApplicationID: in.ApplicationID, DiscoverySource: p.DiscoverySource,
			DiscoveredDeployment: selected, CreatedBy: a.UserID, CreatedAt: time.Now().UTC().Truncate(time.Microsecond)}
		if err := tx.Create(&result).Error; err != nil {
			if errors.Is(deploymentWriteError(err), credential.ErrDeploymentConflict) || strings.Contains(err.Error(), "UNIQUE constraint failed") {
				return delivery.ErrConflict
			}
			return err
		}
		return r.record(tx, result)
	})
	if err != nil {
		return delivery.DiscoveryImport{}, err
	}
	return result, nil
}

func (s *ProjectCIStore) RemoveDiscoveryImport(ctx context.Context, a delivery.DiscoveryActor, key string, id uuid.UUID) error {
	if id == uuid.Nil || key == "" {
		return delivery.ErrInvalid
	}
	r := discoveryReceipt{TeamID: a.TeamID, ActorID: a.UserID, MembershipID: a.MembershipID, KeyHash: delivery.Hash(key), Action: "remove", RequestHash: delivery.Hash(id)}
	return s.discoveryTx(ctx, a, func(tx *gorm.DB, _ int) error {
		if replay, err := r.replay(tx, nil); err != nil || replay {
			return err
		}
		var item delivery.DiscoveryImport
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("team_id=? AND id=?", a.TeamID, id).Take(&item).Error; err != nil {
			return err
		}
		var managed int64
		if err := tx.Model(&handoverRecord{}).Where("team_id=? AND import_id=? AND approved_at IS NOT NULL", a.TeamID, id).Count(&managed).Error; err != nil {
			return err
		}
		if managed != 0 {
			return delivery.ErrConflict
		}
		q := tx.Where("team_id=? AND id=?", a.TeamID, id).Delete(&delivery.DiscoveryImport{})
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return r.record(tx, item)
	})
}
