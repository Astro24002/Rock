package persistence

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/workspace"
	"rock/internal/controlplane/workspaceruntime"
)

func runtimeAvailable(now time.Time) func(*gorm.DB) *gorm.DB {
	return func(db *gorm.DB) *gorm.DB {
		return db.Where("(status = ? AND available_at <= ?) OR (status = ? AND lease_until < ?)", outbox.StatusPending, now, outbox.StatusProcessing, now)
	}
}

func (r *Repository) ClaimWorkspaceRuntime(ctx context.Context, now time.Time, lease time.Duration) (workspaceruntime.Claim, error) {
	var claim workspaceruntime.Claim
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row outboxRow
		query := tx.Where("event_type IN ? AND aggregate_type = ?", []outbox.EventType{outbox.EventWorkspaceRequested, outbox.EventWorkspacePauseRequested, outbox.EventWorkspaceResumeRequested, outbox.EventWorkspaceRecycleRequested}, outbox.AggregateTypeWorkspace).Scopes(runtimeAvailable(now)).Order("created_at ASC, id ASC")
		if tx.Dialector.Name() != "sqlite" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"})
		}
		if err := query.First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return workspaceruntime.ErrNoWork
			}
			return err
		}
		messageID, err := uuid.Parse(row.ID)
		if err != nil {
			return err
		}
		workspaceID, err := uuid.Parse(row.AggregateID)
		if err != nil {
			return err
		}
		token := uuid.New()
		result := tx.Model(&outboxRow{}).Where("id = ?", row.ID).Scopes(runtimeAvailable(now)).Updates(map[string]any{
			"status": outbox.StatusProcessing, "lease_token": token.String(), "lease_until": now.Add(lease), "attempts": gorm.Expr("attempts + 1"), "updated_at": now,
		})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return workspaceruntime.ErrNoWork
		}
		var value workspaceRow
		if err := tx.Where("id = ?", row.AggregateID).First(&value).Error; err != nil {
			return err
		}
		action := workspace.ActionCreate
		switch outbox.EventType(row.EventType) {
		case outbox.EventWorkspacePauseRequested:
			action = workspace.ActionPause
		case outbox.EventWorkspaceResumeRequested:
			action = workspace.ActionResume
		case outbox.EventWorkspaceRecycleRequested:
			action = workspace.ActionRecycle
		}
		if value.Status != string(action.PendingStatus()) && value.Status != string(action.RunningStatus()) {
			return tx.Model(&outboxRow{}).Where("id = ?", row.ID).Updates(map[string]any{"status": outbox.StatusPublished, "lease_token": nil, "lease_until": nil, "updated_at": now}).Error
		}
		if value.Status == string(workspace.StatusRequested) {
			var runtime workspace.Runtime
			if err := json.Unmarshal(value.RuntimeDetails, &runtime); err != nil {
				return err
			}
			runtime.Phase = "starting"
			runtime.ObservedAt = &now
			data, _ := json.Marshal(runtime)
			if err := tx.Model(&workspaceRow{}).Where("id = ?", value.ID).Updates(map[string]any{"status": workspace.StatusProvisioning, "runtime_details": data, "version": gorm.Expr("version + 1"), "updated_at": now}).Error; err != nil {
				return err
			}
		}
		claim = workspaceruntime.Claim{MessageID: messageID, Token: token, WorkspaceID: workspaceID, Action: action}
		return nil
	})
	if err == nil && claim.MessageID == uuid.Nil {
		err = workspaceruntime.ErrNoWork
	}
	return claim, err
}

func (r *Repository) LoadWorkspaceRuntime(ctx context.Context, claim workspaceruntime.Claim) (workspaceruntime.Input, error) {
	w, err := r.FindWorkspace(ctx, claim.WorkspaceID)
	if err != nil {
		return workspaceruntime.Input{}, err
	}
	if claim.Action == workspace.ActionPause || claim.Action == workspace.ActionRecycle {
		return workspaceruntime.Input{Workspace: w}, nil
	}
	t, err := r.FindTeam(ctx, w.TeamID)
	if err != nil {
		return workspaceruntime.Input{}, err
	}
	u, err := r.FindUser(ctx, w.OwnerUserID)
	if err != nil {
		return workspaceruntime.Input{}, err
	}
	member, err := r.FindEffectiveMembership(ctx, w.OwnerUserID, w.TeamID, time.Now().UTC())
	if errors.Is(err, team.ErrAccessDenied) || (err == nil && (!u.IsActive() || t.Status != team.TeamStatusActive || !member.Membership.Role.CanDevelop())) {
		return workspaceruntime.Input{}, workspaceruntime.Fail("WORKSPACE_OWNER_NOT_ELIGIBLE")
	}
	if err != nil {
		return workspaceruntime.Input{}, err
	}
	p, err := r.FindProject(ctx, w.ProjectID)
	if err != nil {
		return workspaceruntime.Input{}, err
	}
	if p.TeamID != w.TeamID {
		return workspaceruntime.Input{}, workspaceruntime.Fail("PROJECT_NOT_FOUND")
	}
	configuration := devenvironment.Configuration{ImageReference: w.ImageReference}
	if w.EnvironmentVersionID != nil {
		version, err := r.FindDevelopmentEnvironmentVersion(ctx, *w.EnvironmentVersionID)
		if err != nil {
			return workspaceruntime.Input{}, err
		}
		configuration = version.Configuration
		if configuration.ImageReference != w.ImageReference {
			return workspaceruntime.Input{}, workspaceruntime.Fail("WORKSPACE_IMAGE_MISMATCH")
		}
	}
	if err := configuration.Normalize(); err != nil {
		return workspaceruntime.Input{}, workspaceruntime.Fail("WORKSPACE_IMAGE_CONFIGURATION_INVALID")
	}
	return workspaceruntime.Input{Workspace: w, RepositoryURL: p.RepositoryURL, Configuration: configuration}, nil
}

func (r *Repository) RenewWorkspaceRuntime(ctx context.Context, claim workspaceruntime.Claim, now time.Time, lease time.Duration) error {
	result := r.runtimeLease(ctx, claim, now).Updates(map[string]any{"lease_until": now.Add(lease), "updated_at": now})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return workspaceruntime.ErrLeaseLost
	}
	return nil
}

func (r *Repository) runtimeLease(ctx context.Context, claim workspaceruntime.Claim, now time.Time) *gorm.DB {
	return r.db.WithContext(ctx).Model(&outboxRow{}).Where("id = ? AND aggregate_id = ? AND status = ? AND lease_token = ? AND lease_until >= ?", claim.MessageID.String(), claim.WorkspaceID.String(), outbox.StatusProcessing, claim.Token.String(), now)
}

func (r *Repository) writeRuntime(ctx context.Context, claim workspaceruntime.Claim, value workspace.Runtime, code *string, now time.Time) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Lock and fence every observation against the lease, including its expiry.
		var row outboxRow
		query := NewRepository(tx).runtimeLease(ctx, claim, now)
		if tx.Dialector.Name() != "sqlite" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := query.First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return workspaceruntime.ErrLeaseLost
			}
			return err
		}
		value.ObservedAt = &now
		var current workspaceRow
		if err := tx.Where("id = ?", claim.WorkspaceID.String()).First(&current).Error; err != nil {
			return err
		}
		var previous workspace.Runtime
		if err := json.Unmarshal(current.RuntimeDetails, &previous); err != nil {
			return err
		}
		if value.Backend == "" && previous.Backend != "" {
			value = previous
			value.ObservedAt = &now
		}
		if (previous.Backend != "" && value.Backend != previous.Backend) ||
			(previous.OwnershipNamespace() != "" && value.OwnershipNamespace() != previous.OwnershipNamespace()) ||
			(previous.VolumeUID != "" && (value.VolumeUID != previous.VolumeUID || value.VolumeName != previous.VolumeName)) ||
			(previous.NetworkPolicyUID != "" && previous.NetworkPolicyUID != value.NetworkPolicyUID) {
			return workspaceruntime.Fail("WORKSPACE_RESOURCE_CONFLICT")
		}
		value.AccessGeneration = previous.AccessGeneration
		value.Action = claim.Action
		if !value.Action.Valid() {
			value.Action = workspace.ActionCreate
		}
		updates := map[string]any{"updated_at": now}
		if code != nil {
			value.ErrorCode = *code
			action := claim.Action
			if !action.Valid() {
				action = workspace.ActionCreate
			}
			state, eventState := action.CompletedStatus(), outbox.StatusPublished
			value.Phase = string(state)
			if *code != "" {
				state, eventState, value.Phase = workspace.StatusFailed, outbox.StatusFailed, "failed"
			}
			updates["status"], updates["version"] = state, gorm.Expr("version + 1")
			value.Health = nil
			if state == workspace.StatusReady {
				value.Health = &workspace.Health{Status: "healthy", CheckedAt: &now}
			}
			if err := tx.Model(&outboxRow{}).Where("id = ?", row.ID).Updates(map[string]any{"status": eventState, "last_error": *code, "lease_token": nil, "lease_until": nil, "updated_at": now}).Error; err != nil {
				return err
			}
		}
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		updates["runtime_details"] = data
		action := claim.Action
		if !action.Valid() {
			action = workspace.ActionCreate
		}
		result := tx.Model(&workspaceRow{}).Where("id = ? AND status = ?", claim.WorkspaceID.String(), action.RunningStatus()).Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return workspaceruntime.ErrLeaseLost
		}
		return nil
	})
}

func (r *Repository) ObserveWorkspaceRuntime(ctx context.Context, claim workspaceruntime.Claim, value workspace.Runtime, now time.Time) error {
	return r.writeRuntime(ctx, claim, value, nil, now)
}

func (r *Repository) FinishWorkspaceRuntime(ctx context.Context, claim workspaceruntime.Claim, value workspace.Runtime, code string, now time.Time) error {
	return r.writeRuntime(ctx, claim, value, &code, now)
}

func (r *Repository) RetryWorkspace(ctx context.Context, id uuid.UUID, version int, now time.Time) error {
	w, err := r.FindWorkspace(ctx, id)
	if err != nil {
		return err
	}
	if w.Status != workspace.StatusFailed {
		return ErrWorkspaceVersionConflict
	}
	action := w.Runtime.Action
	if !action.Valid() {
		action = workspace.ActionCreate
	}
	return r.QueueWorkspaceAction(ctx, w, version, action, now)
}

func (r *Repository) QueueWorkspaceAction(ctx context.Context, w workspace.Workspace, version int, action workspace.Action, now time.Time) error {
	value := w.Runtime
	value.Action = action
	value.AccessGeneration = uuid.NewString()
	value.Phase = string(action) + "_queued"
	value.ErrorCode = ""
	value.IDEReady = false
	value.SSHReady = false
	value.Health = nil
	value.ObservedAt = &now
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	result := r.db.WithContext(ctx).Model(&workspaceRow{}).Where("id = ? AND version = ? AND status = ?", w.ID.String(), version, w.Status).
		Updates(map[string]any{"status": action.PendingStatus(), "runtime_details": data, "version": gorm.Expr("version + 1"), "updated_at": now})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrWorkspaceVersionConflict
	}
	if err := r.db.WithContext(ctx).Where("workspace_id = ?", w.ID.String()).Delete(&workspaceTicketRow{}).Error; err != nil {
		return err
	}
	if err := r.db.WithContext(ctx).Where("workspace_id = ?", w.ID.String()).Delete(&workspaceSessionRow{}).Error; err != nil {
		return err
	}
	return nil
}
