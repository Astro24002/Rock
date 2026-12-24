package persistence

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/resources"
)

func (r *Repository) CheckUnclaimed(ctx context.Context, ns, kind, name string) error {
	var count int64
	if err := r.db.WithContext(ctx).Model(&delivery.Claim{}).Where("namespace=? AND kind=? AND name=?", ns, kind, name).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return resources.ErrManaged
	}
	return nil
}

func (r *Repository) CreationGrant(ctx context.Context, team uuid.UUID, ns string) (resources.Grant, error) {
	var g namespaceGrant
	db := r.db.WithContext(ctx)
	err := db.Where("team_id=? AND namespace=?", team, ns).Take(&g).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return resources.Grant{}, resources.ErrDenied
	}
	if err != nil {
		return resources.Grant{}, err
	}
	if g.Environment != nil {
		var env credential.DeliveryEnvironment
		if err := db.Where("team_id=? AND id=?", team, *g.Environment).Take(&env).Error; err != nil {
			return resources.Grant{}, err
		}
		if !env.AllowDirect() || env.EffectiveAccess() != "normal" {
			return resources.Grant{}, resources.ErrCreationProtected
		}
	}
	return resources.Grant(g), nil
}

func (r *Repository) SavePreflight(ctx context.Context, submission *resources.ResourceSubmission) error {
	return r.db.WithContext(ctx).Create(submission).Error
}

// Only one caller may move a matching, unexpired preflight into the writing state.
func (r *Repository) ClaimPreflight(ctx context.Context, submission resources.ResourceSubmission) error {
	result := r.db.WithContext(ctx).Model(&resources.ResourceSubmission{}).
		Where("id=? AND team_id=? AND actor_id=? AND membership_id=?", submission.ID, submission.TeamID, submission.ActorID, submission.MembershipID).
		Where("namespace=? AND namespace_uid=? AND revision=? AND digest=?", submission.Namespace, submission.NamespaceUID, submission.Revision, submission.Digest).
		Where("status='checked' AND created_at>?", time.Now().UTC().Add(-5*time.Minute)).Update("status", "creating")
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return resources.ErrPlan
	}
	return nil
}

func (r *Repository) FinishCreation(ctx context.Context, id uuid.UUID, status, items string) error {
	result := r.db.WithContext(ctx).Model(&resources.ResourceSubmission{}).Where("id=? AND status='creating'", id).
		Updates(map[string]any{"status": status, "items": items, "digest": ""})
	if result.Error != nil || result.RowsAffected != 1 {
		return resources.ErrUnavailable
	}
	return nil
}
