package persistence

import (
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/artifact"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/projectci"
)

func (r *Repository) ClaimArtifact(ctx context.Context, now time.Time) (artifact.Claim, error) {
	c, err := r.claimCIEvent(ctx, now, outbox.EventArtifactDiscovered)
	if err != nil {
		return artifact.Claim{}, err
	}
	claim := artifact.Claim{MessageID: c.MessageID, Token: c.Token}
	err = r.db.WithContext(ctx).Table("artifact_origins o").
		Select("o.id AS origin_id, o.team_id, o.registry_key, o.registry_version, o.registry_namespace AS namespace, a.registry_host, a.repository, a.digest, e.attempts AS attempt").
		Joins("JOIN artifacts a ON a.team_id=o.team_id AND a.id=o.artifact_id").
		Joins("JOIN outbox_messages e ON e.operation_id=o.run_id AND e.id=? AND e.lease_token=?", c.MessageID.String(), c.Token.String()).
		Where("o.run_id=? AND o.output_name='image'", c.RunID.String()).Take(&claim).Error
	return claim, err
}

func (r *Repository) FinishArtifact(ctx context.Context, c artifact.Claim, outcome artifact.Outcome, now time.Time) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if outcome.Availability == "available" {
			var cfg teamRegistryRow
			current := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("team_id=? AND registry_key=?", c.TeamID.String(), c.RegistryKey).Limit(1).Find(&cfg)
			if current.Error != nil {
				return current.Error
			}
			if !cfg.IsImage() || cfg.Version != c.RegistryVersion || cfg.Endpoint != "https://"+c.RegistryHost {
				outcome = artifact.Outcome{Availability: "rejected", Reason: "REGISTRY_CHANGED"}
			}
		}
		state, next := outbox.StatusPublished, now
		if outcome.Retry && c.Attempt < 4 {
			state = outbox.StatusPending
			next = now.Add(5 * time.Second * time.Duration(1<<c.Attempt))
			outcome.Availability = "pending"
		} else if outcome.Availability != "available" {
			state = outbox.StatusFailed
		}
		origin := tx.Model(&artifactOriginRow{}).Where("team_id=? AND id=?", c.TeamID.String(), c.OriginID.String())
		res := tx.Model(&outboxRow{}).Where("id=? AND event_type=? AND lease_token=? AND lease_until>=? AND status=?", c.MessageID.String(), outbox.EventArtifactDiscovered, c.Token.String(), now, outbox.StatusProcessing).
			Where("aggregate_type=? AND aggregate_id=operation_id AND operation_id IN (?)", outbox.AggregateTypeProjectCI, origin.Session(&gorm.Session{}).Select("run_id")).
			Updates(map[string]any{"status": state, "available_at": next, "updated_at": now, "lease_token": nil, "lease_until": nil, "last_error": outcome.Reason})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return projectci.ErrLeaseLost
		}
		res = origin.Updates(map[string]any{"availability": outcome.Availability, "reason": outcome.Reason, "checked_at": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return projectci.ErrLeaseLost
		}
		return nil
	})
}
