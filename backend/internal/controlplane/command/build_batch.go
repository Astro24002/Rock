package command

import (
	"context"

	"github.com/google/uuid"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/team"
)

// The batch has a separate idempotency record. Each child operation remains
// independent for dispatch, cancellation, verification and retry.
func (s *Service) RunBuildBatch(ctx context.Context, actor Actor, b projectci.BuildBatch) (operation.Operation, error) {
	if b.ID == uuid.Nil || b.ActorID != actor.UserID || actor.Scope.MembershipRole == nil || !actor.Scope.MembershipRole.CanDevelop() || !projectci.BuildEnabled(b.ProjectID) || len(b.Items) == 0 || len(b.Items) > projectci.MaxBatchPlans {
		return operation.Operation{}, ErrInvalidCommand
	}
	if err := s.authorizeDelivery(ctx, actor, b.TeamID); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(b)
	if err != nil {
		return operation.Operation{}, err
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeProjectCIRun, b.ID.String(), payload, hash, nil, nil, now)
	var p project.Project
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		if _, err := prepareActiveWriter(ctx, tx, actor, b.TeamID, op.ID, now, team.Role.CanDevelop); err != nil {
			return err
		}
		store, ok := tx.(projectCICommandStore)
		if !ok {
			return projectci.ErrNotConfigured
		}
		p, err = store.FindProject(ctx, b.ProjectID)
		if err != nil {
			return err
		}
		if p.TeamID != b.TeamID || p.Status != project.StatusActive || p.SourceKind() != project.SourceGit || !s.clock.Now().Before(b.ExpiresAt) {
			return projectci.ErrConflict
		}
		return nil
	}, func(tx persistence.CommandStore) error {
		store, ok := tx.(interface {
			projectCICommandStore
			PlanConfig(context.Context, project.Project, uuid.UUID, string, string, projectci.PlanSelection) (projectci.Config, error)
		})
		if !ok {
			return projectci.ErrNotConfigured
		}
		for _, item := range b.Items {
			if item.Issue != "" || item.RunID == uuid.Nil {
				return ErrInvalidCommand
			}
			sel := projectci.PlanSelection{ID: item.ID, Version: item.Version, SnapshotID: b.SnapshotID.String(), Tree: item.Build.Tree}
			cfg, err := store.PlanConfig(ctx, p, item.RunID, b.Branch, b.Commit, sel)
			if err != nil {
				return err
			}
			if cfg.Namespace != b.Namespace || cfg.RegistryVersion != item.RegistryVersion || cfg.Dockerfile == nil || *cfg.Dockerfile != item.Build {
				return projectci.ErrConflict
			}
			cfg.Dockerfile.BatchID = b.ID.String()
			input := RunProjectCI{TeamID: p.TeamID, ProjectID: p.ID, Branch: b.Branch, Commit: b.Commit, BuildPlan: &sel}
			data, digest, err := payloadAndHash(input)
			if err != nil {
				return err
			}
			child := newOperation(actor, operation.TypeProjectCIRun, "batch-run:"+item.RunID.String(), data, digest, &p.TeamID, nil, now)
			child.ID = item.RunID
			if err = tx.CreateOperation(ctx, child); err != nil {
				return err
			}
			run := projectci.Run{ID: item.RunID, TeamID: p.TeamID, ProjectID: p.ID, RequestedBy: actor.UserID, RepositoryURL: p.RepositoryURL, Branch: b.Branch, Commit: b.Commit, Configuration: cfg, WorkflowName: projectci.WorkflowName(item.RunID), CreatedAt: now, UpdatedAt: now, Result: projectci.Result{Status: "pending", Steps: []projectci.Step{}}}
			if err = store.CreateProjectCIRun(ctx, run); err != nil {
				return err
			}
			if err = tx.CreateOutbox(ctx, newOutbox(run.ID, outbox.EventProjectCIRequested, outbox.AggregateTypeProjectCI, run.ID, now)); err != nil {
				return err
			}
			if err = tx.UpdateOperationStatus(ctx, run.ID, operation.StatusSucceeded, "", now); err != nil {
				return err
			}
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}
