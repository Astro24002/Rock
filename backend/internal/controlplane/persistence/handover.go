package persistence

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/team"
)

type handoverRecord struct {
	delivery.Handover     `gorm:"embedded"`
	TeamID, ImportID, UID uuid.UUID
	RequesterMembership   uuid.UUID
	RequesterVersion      int
	credential.Envelope   `gorm:"embedded"`
}

func (handoverRecord) TableName() string { return "discovery_handovers" }

func (p handoverRecord) digest(item delivery.DiscoveryImport) string {
	return delivery.Hash([]any{"manual-to-rock", p.ID, p.TeamID, p.RequestedBy, p.RequesterMembership,
		p.RequesterVersion, item, p.Images, p.RequestedAt.UTC(), p.ExpiresAt.UTC()})
}

func attachHandovers(tx *gorm.DB, tid uuid.UUID, items []delivery.DiscoveryImport) error {
	if len(items) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(items))
	for i := range items {
		ids[i] = items[i].ID
	}
	var rows []handoverRecord
	latest := tx.Table("discovery_handovers h").Select("h.id").Where("h.team_id=? AND h.import_id=discovery_handovers.import_id", tid).Order("h.requested_at DESC, h.id DESC").Limit(1)
	if err := tx.Omit("Ciphertext", "KeyID").Where("team_id=? AND import_id IN ? AND id=(?)", tid, ids, latest).Find(&rows).Error; err != nil {
		return err
	}
	byImport := make(map[uuid.UUID]*delivery.Handover, len(rows))
	for i := range rows {
		byImport[rows[i].ImportID] = &rows[i].Handover
	}
	for i := range items {
		items[i].Handover = byImport[items[i].ID]
	}
	return nil
}

func (s *ProjectCIStore) Handover(ctx context.Context, a delivery.DiscoveryActor, key string, id uuid.UUID, in delivery.HandoverRequest) (delivery.Handover, error) {
	return s.handover(ctx, a, key, id, in, s.verifyExternalImages)
}

type imageVerifier func(context.Context, uuid.UUID, []string) ([]delivery.ExternalImage, error)

func (s *ProjectCIStore) handover(ctx context.Context, a delivery.DiscoveryActor, key string, id uuid.UUID, in delivery.HandoverRequest, verify imageVerifier) (delivery.Handover, error) {
	var empty delivery.Handover
	approve := in.PlanHash != ""
	if key == "" || id == uuid.Nil || !in.Valid(approve) {
		return empty, delivery.ErrInvalid
	}
	r := discoveryReceipt{TeamID: a.TeamID, ActorID: a.UserID, MembershipID: a.MembershipID, KeyHash: delivery.Hash(key), Action: "handover", RequestHash: delivery.Hash([]any{id, in})}
	if approve {
		r.Action = "approve"
	}
	var item delivery.DiscoveryImport
	var target credential.DeploymentTarget
	var plan handoverRecord
	var version int
	var replay bool
	// Never hold a database lock over network I/O. Both passes check the
	// current writer, grants, target and outstanding plan under the same locks.
	check := func(tx *gorm.DB, v int) error {
		if version != 0 && version != v {
			return delivery.ErrProtected
		}
		version = v
		var err error
		plan = handoverRecord{}
		replay, err = r.replay(tx, nil)
		if err != nil {
			return err
		}
		if replay {
			return tx.Omit("Ciphertext").Where("team_id=? AND id=?", a.TeamID, r.HandoverID).Take(&plan).Error
		}
		lock := clause.Locking{Strength: "UPDATE"}
		if err := tx.Clauses(lock).Where("team_id=? AND id=?", a.TeamID, id).Take(&item).Error; err != nil {
			return err
		}
		if item.Manager != "manual" {
			return delivery.ErrConflict
		}
		target, err = discoveryTarget(tx, a.TeamID, item.TargetID, item.TargetVersion)
		if err != nil {
			return err
		}
		var env credential.DeliveryEnvironment
		if err := tx.Clauses(lock).Where("team_id=? AND id=?", a.TeamID, target.EnvironmentID).Take(&env).Error; err != nil {
			return err
		}
		if !env.AllowDirect() || env.EffectiveAccess() != "normal" {
			return delivery.ErrProtected
		}
		if err := discoveryApplication(tx, a.TeamID, item.ApplicationID); err != nil {
			return err
		}
		var claim delivery.Claim
		q := tx.Clauses(lock).Where("cluster_uid=? AND namespace=? AND kind='Deployment' AND name=?", item.ClusterUID, item.Namespace, item.Name).Limit(1).Find(&claim)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected > 0 {
			return delivery.ErrConflict
		}
		q = tx.Clauses(lock).Where("team_id=? AND import_id=?", a.TeamID, id).Order("requested_at DESC, id DESC").Limit(1).Find(&plan)
		if q.Error != nil {
			return q.Error
		}
		active := plan.ExpiresAt.After(time.Now())
		if plan.ApprovedAt != nil || approve != active {
			return delivery.ErrConflict
		}
		if !approve {
			return nil
		}
		if plan.PlanHash != in.PlanHash || plan.UID != item.UID || plan.digest(item) != in.PlanHash {
			return delivery.ErrConflict
		}
		if plan.RequestedBy == a.UserID {
			return delivery.ErrProtected
		}
		var m membershipRow
		err = effectiveMembershipQuery(tx, plan.RequestedBy, time.Now().UTC()).Clauses(lock).Where("team_memberships.team_id=? AND team_memberships.id=?", a.TeamID, plan.RequesterMembership).Take(&m).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err != nil || m.Version != plan.RequesterVersion || !team.Role(m.Role).Has(team.RoleAdmin) {
			return delivery.ErrProtected
		}
		return nil
	}
	if err := s.discoveryTx(ctx, a, check); err != nil {
		return empty, err
	}
	if replay {
		return plan.Handover, nil
	}
	images, err := verify(ctx, a.TeamID, item.Images)
	if err != nil {
		return empty, err
	}
	backup, err := delivery.InspectHandover(ctx, s.vault, s.resolveKubeTarget, target, a, version, item)
	if err != nil {
		return empty, err
	}
	err = s.discoveryTx(ctx, a, func(tx *gorm.DB, v int) error {
		if err := check(tx, v); err != nil || replay {
			return err
		}
		if err := lockExternalImages(tx, a.TeamID, images); err != nil {
			return err
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		if !approve {
			plan = handoverRecord{
				Handover: delivery.Handover{ID: uuid.New(), RequestedBy: a.UserID, RequestedAt: now, ExpiresAt: now.Add(15 * time.Minute), Images: images},
				TeamID:   a.TeamID, ImportID: id, UID: item.UID, RequesterMembership: a.MembershipID, RequesterVersion: v, Envelope: backup,
			}
			plan.PlanHash = plan.digest(item)
			if err := tx.Create(&plan).Error; err != nil {
				return err
			}
		} else {
			if !slices.Equal(images, plan.Images) || !now.Before(plan.ExpiresAt) {
				return delivery.ErrConflict
			}
			before, err := s.vault.OpenDiscoveryBackup(a.TeamID, id, item.UID, plan.Envelope)
			if err != nil {
				return delivery.ErrConflict
			}
			defer clear(before)
			after, err := s.vault.OpenDiscoveryBackup(a.TeamID, id, item.UID, backup)
			if err != nil {
				return delivery.ErrConflict
			}
			defer clear(after)
			if !bytes.Equal(before, after) {
				return delivery.ErrConflict
			}
			claim := delivery.Claim{ClusterUID: item.ClusterUID, Namespace: item.Namespace, Kind: "Deployment", Name: item.Name, TeamID: a.TeamID, HandoverID: &plan.ID}
			if err := tx.Omit("BindingID", "ComponentID").Create(&claim).Error; err != nil {
				if errors.Is(deploymentWriteError(err), credential.ErrDeploymentConflict) || strings.Contains(err.Error(), "UNIQUE constraint failed") {
					return delivery.ErrConflict
				}
				return err
			}
			plan.ApprovedBy, plan.ApprovedAt = &a.UserID, &now
			q := tx.Model(&plan).Where("approved_at IS NULL").Updates(map[string]any{"approved_by": a.UserID, "approved_at": now})
			if q.Error != nil {
				return q.Error
			}
			if q.RowsAffected != 1 {
				return delivery.ErrConflict
			}
		}
		r.HandoverID = &plan.ID
		return r.record(tx, item)
	})
	if err != nil {
		return empty, err
	}
	return plan.Handover, nil
}
