package command

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/authorization"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/project"
)

type UpdateProjectRepositoryCredential struct {
	TeamID          uuid.UUID  `json:"team_id"`
	ProjectID       uuid.UUID  `json:"project_id"`
	ExpectedVersion int        `json:"expected_version"`
	CredentialID    *uuid.UUID `json:"credential_id"`
}

func (c UpdateProjectRepositoryCredential) Validate() error {
	if c.TeamID == uuid.Nil || c.ProjectID == uuid.Nil || c.ExpectedVersion < 1 || (c.CredentialID != nil && *c.CredentialID == uuid.Nil) {
		return ErrInvalidCommand
	}
	return nil
}

type projectCredentialStore interface {
	FindProject(context.Context, uuid.UUID) (project.Project, error)
	FindUsableProjectGitCredential(context.Context, uuid.UUID, uuid.UUID, string, time.Time) (credential.Metadata, error)
	UpdateProjectRepositoryCredential(context.Context, uuid.UUID, int, *uuid.UUID, time.Time) (project.Project, error)
}

func (s *Service) UpdateProjectRepositoryCredential(ctx context.Context, actor Actor, key string, input UpdateProjectRepositoryCredential) (operation.Operation, error) {
	if err := requireKey(key); err != nil {
		return operation.Operation{}, err
	}
	if err := input.Validate(); err != nil {
		return operation.Operation{}, err
	}
	if err := s.authorizer.CanManageTeam(ctx, actor, input.TeamID); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(input)
	if err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeProjectRepositoryCredentialUpdate, key, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		admin, err := prepareCredentialCommand(ctx, tx, actor, input.TeamID, op.ID, now)
		if err != nil {
			return err
		}
		if !admin {
			return expected("TEAM_ADMIN_REQUIRED", authorization.ErrTeamAdminRequired)
		}
		store, ok := tx.(projectCredentialStore)
		if !ok {
			return errors.New("project credential store unavailable")
		}
		p, err := store.FindProject(ctx, input.ProjectID)
		if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && (p.TeamID != input.TeamID || p.Status != project.StatusActive)) {
			return expected(CodeProjectNotFound, ErrProjectNotFound)
		}
		if err != nil {
			return err
		}
		if p.SourceKind() != project.SourceGit {
			return ErrInvalidCommand
		}
		if input.CredentialID != nil {
			m, err := store.FindUsableProjectGitCredential(ctx, input.TeamID, *input.CredentialID, p.RepositoryURL, now)
			if errors.Is(err, credential.ErrNotFound) || (err == nil && m.Ownership != "team" && m.OwnerUserID != actor.UserID) {
				return expected("CREDENTIAL_NOT_FOUND", credential.ErrNotFound)
			}
			if err != nil {
				return err
			}
		}
		return nil
	}, func(tx persistence.CommandStore) error {
		store := tx.(projectCredentialStore)
		_, err := store.UpdateProjectRepositoryCredential(ctx, input.ProjectID, input.ExpectedVersion, input.CredentialID, now)
		if errors.Is(err, persistence.ErrProjectConfigVersionConflict) {
			return expected(CodeConcurrentModification, ErrConcurrentModification)
		}
		if err != nil {
			return err
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventProjectRepositoryCredentialUpdated, outbox.AggregateTypeProject, input.ProjectID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}
