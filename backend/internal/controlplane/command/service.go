package command

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/authorization"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/scope"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/workspace"
)

var (
	ErrIdempotencyKeyRequired         = errors.New("idempotency key is required")
	ErrIdempotencyConflict            = persistence.ErrOperationIdempotencyConflict
	ErrInvalidCommand                 = errors.New("invalid command")
	ErrTeamSlugAlreadyExists          = errors.New("team slug already exists")
	ErrUserInactive                   = errors.New("user is inactive")
	ErrTeamNotFound                   = errors.New("team not found")
	ErrMembershipAlreadyActive        = errors.New("membership already active")
	ErrMembershipNotActive            = errors.New("membership not active")
	ErrConcurrentModification         = errors.New("concurrent modification")
	ErrProjectSlugAlreadyExists       = errors.New("project slug already exists")
	ErrProjectRepositoryAlreadyExists = errors.New("project repository already exists")
	ErrWorkspaceNameAlreadyExists     = persistence.ErrWorkspaceNameAlreadyExists
	ErrWorkspaceBranchAlreadyActive   = persistence.ErrWorkspaceBranchAlreadyActive
	ErrWorkspaceNotFound              = errors.New("workspace not found")
	ErrWorkspaceOwnerNotEligible      = errors.New("workspace owner is not an eligible team developer")
)

const (
	CodeTeamSlugAlreadyExists          = "TEAM_SLUG_ALREADY_EXISTS"
	CodeProjectSlugAlreadyExists       = "PROJECT_SLUG_ALREADY_EXISTS"
	CodeProjectRepositoryAlreadyExists = "PROJECT_REPOSITORY_ALREADY_EXISTS"
	CodeWorkspaceBranchAlreadyActive   = "WORKSPACE_BRANCH_ALREADY_ACTIVE"
	CodeWorkspaceNotFound              = "WORKSPACE_NOT_FOUND"
	CodeWorkspaceOwnerNotEligible      = "WORKSPACE_OWNER_NOT_ELIGIBLE"
	CodeTeamDeveloperRequired          = "TEAM_DEVELOPER_REQUIRED"
	CodeUserNotFound                   = "USER_NOT_FOUND"
	CodeUserInactive                   = "USER_INACTIVE"
	CodeTeamNotFound                   = "TEAM_NOT_FOUND"
	CodeMembershipAlreadyActive        = "MEMBERSHIP_ALREADY_ACTIVE"
	CodeMembershipNotActive            = "MEMBERSHIP_NOT_ACTIVE"
	CodeConcurrentModification         = "CONCURRENT_MODIFICATION"
)

type Actor = authorization.Actor

type Authorizer interface {
	RequirePlatformAdmin(context.Context, authorization.Actor) error
	CanManageTeam(context.Context, authorization.Actor, uuid.UUID) error
}

type projectAuthorizer interface {
	CanCreateProject(context.Context, Actor, uuid.UUID) error
}

type WorkspaceCommandStore interface {
	FindProject(context.Context, uuid.UUID) (project.Project, error)
	FindWorkspace(context.Context, uuid.UUID) (workspace.Workspace, error)
	FindEffectiveMembership(context.Context, uuid.UUID, uuid.UUID, time.Time) (team.MembershipContext, error)
	CreateWorkspace(context.Context, workspace.Workspace) error
	UpdateWorkspaceNote(context.Context, uuid.UUID, int, string, time.Time) (workspace.Workspace, error)
}

type Clock interface{ Now() time.Time }

type Store interface {
	persistence.CommandTransactionRunner
}

type Service struct {
	environmentRegistryPrefix string
	credentialVault           *credential.Vault
	store                     Store
	authorizer                Authorizer
	clock                     Clock
}

func NewService(store Store, authorizer Authorizer, clock Clock) *Service {
	return &Service{store: store, authorizer: authorizer, clock: clock}
}

func (s *Service) CreateTeam(ctx context.Context, actor Actor, idempotencyKey string, command CreateTeam) (operation.Operation, error) {
	if err := requireKey(idempotencyKey); err != nil {
		return operation.Operation{}, err
	}
	if err := command.Normalize(); err != nil || team.Reserved(command.Slug, command.Name) {
		return operation.Operation{}, ErrInvalidCommand
	}
	if err := s.authorizer.RequirePlatformAdmin(ctx, actor); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(command)
	if err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeTeamCreate, idempotencyKey, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, noPreparation, func(tx persistence.CommandStore) error {
		created := team.Team{ID: uuid.New(), Slug: command.Slug, Name: command.Name, Note: command.Note, Status: team.TeamStatusActive, ConfigVersion: 1, CreatedAt: now, UpdatedAt: now}
		if err := tx.CreateTeam(ctx, created); err != nil {
			if errors.Is(err, persistence.ErrTeamSlugAlreadyExists) {
				return expected(CodeTeamSlugAlreadyExists, ErrTeamSlugAlreadyExists)
			}
			return err
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventTeamCreated, outbox.AggregateTypeTeam, created.ID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}

func (s *Service) CreateProject(ctx context.Context, actor Actor, idempotencyKey string, command CreateProject) (operation.Operation, error) {
	if err := requireKey(idempotencyKey); err != nil {
		return operation.Operation{}, err
	}
	if err := command.Normalize(); err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	authorizer, ok := s.authorizer.(projectAuthorizer)
	if !ok {
		return operation.Operation{}, authorization.ErrTeamDeveloperRequired
	}
	if err := authorizer.CanCreateProject(ctx, actor, command.TeamID); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(command)
	if err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeProjectCreate, idempotencyKey, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		value, err := tx.FindTeam(ctx, command.TeamID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return expected(CodeTeamNotFound, ErrTeamNotFound)
		}
		if err != nil {
			return err
		}
		if err := tx.UpdateOperationTargets(ctx, op.ID, &value.ID, nil, now); err != nil {
			return err
		}
		if value.Status != team.TeamStatusActive {
			return expected(CodeTeamNotFound, ErrTeamNotFound)
		}
		return nil
	}, func(tx persistence.CommandStore) error {
		projectStore, ok := tx.(persistence.ProjectCommandStore)
		if !ok {
			return errors.New("project command store is unavailable")
		}
		created := project.Project{
			ID: uuid.New(), TeamID: command.TeamID, Slug: command.Slug, Name: command.Name,
			Description: command.Description, RepositoryURL: command.RepositoryURL, DefaultBranch: command.DefaultBranch,
			Status: project.StatusActive, ConfigVersion: 1, CreatedAt: now, UpdatedAt: now,
		}
		if created.RepositoryURL == "" {
			created.Source = project.SourceNone
		}
		if err := projectStore.CreateProject(ctx, created); err != nil {
			switch {
			case errors.Is(err, project.ErrTotalLimit), errors.Is(err, project.ErrDailyLimit), errors.Is(err, project.ErrMonthlyLimit), errors.Is(err, project.ErrYearLimit):
				return expected("PROJECT_LIMIT_REACHED", err)
			case errors.Is(err, persistence.ErrProjectSlugAlreadyExists):
				return expected(CodeProjectSlugAlreadyExists, ErrProjectSlugAlreadyExists)
			case errors.Is(err, persistence.ErrProjectRepositoryAlreadyExists):
				return expected(CodeProjectRepositoryAlreadyExists, ErrProjectRepositoryAlreadyExists)
			default:
				return err
			}
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventProjectCreated, outbox.AggregateTypeProject, created.ID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}

func (s *Service) CreateWorkspace(ctx context.Context, actor Actor, idempotencyKey string, command CreateWorkspace) (operation.Operation, error) {
	if err := requireKey(idempotencyKey); err != nil {
		return operation.Operation{}, err
	}
	if command.OwnerUserID == nil {
		ownerID := actor.UserID
		command.OwnerUserID = &ownerID
	}
	if err := command.Normalize(); err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	authorizer, ok := s.authorizer.(projectAuthorizer)
	if !ok {
		return operation.Operation{}, authorization.ErrTeamDeveloperRequired
	}
	if err := authorizer.CanCreateProject(ctx, actor, command.TeamID); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(command)
	if err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	now := s.clock.Now().UTC()
	teamID := command.TeamID
	ownerID := *command.OwnerUserID
	for attempt := 0; attempt < 5; attempt++ {
		workspaceID := uuid.New()
		op := newOperation(actor, operation.TypeWorkspaceCreate, idempotencyKey, payload, hash, nil, nil, now)
		var value workspace.Workspace
		result, createErr := s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
			workspaceStore, ok := tx.(WorkspaceCommandStore)
			if !ok {
				return errors.New("workspace command store is unavailable")
			}
			teamValue, err := tx.FindTeam(ctx, command.TeamID)
			if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && teamValue.Status != team.TeamStatusActive) {
				return expected(CodeTeamNotFound, ErrTeamNotFound)
			}
			if err != nil {
				return err
			}
			if err := tx.UpdateOperationTargets(ctx, op.ID, &teamID, nil, now); err != nil {
				return err
			}
			if err := requireWorkspaceWriter(ctx, workspaceStore, actor, command.TeamID, now); err != nil {
				return err
			}
			projectValue, err := workspaceStore.FindProject(ctx, command.ProjectID)
			if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && (projectValue.TeamID != command.TeamID || projectValue.Status != project.StatusActive)) {
				return expected(CodeWorkspaceNotFound, ErrWorkspaceNotFound)
			}
			if err != nil {
				return err
			}
			if projectValue.SourceKind() != project.SourceGit {
				return ErrInvalidCommand
			}
			owner, err := tx.FindUser(ctx, ownerID)
			if errors.Is(err, identity.ErrUserNotFound) {
				return expected(CodeUserNotFound, identity.ErrUserNotFound)
			}
			if err != nil {
				return err
			}
			if err := tx.UpdateOperationTargets(ctx, op.ID, &teamID, &ownerID, now); err != nil {
				return err
			}
			if !owner.IsActive() {
				return expected(CodeUserInactive, ErrUserInactive)
			}
			ownerMembership, err := workspaceStore.FindEffectiveMembership(ctx, ownerID, command.TeamID, now)
			if errors.Is(err, team.ErrAccessDenied) {
				return expected(CodeWorkspaceOwnerNotEligible, ErrWorkspaceOwnerNotEligible)
			}
			if err != nil {
				return err
			}
			if ownerMembership.Team.ID != command.TeamID || ownerMembership.Team.Status != team.TeamStatusActive || ownerMembership.Membership.TeamID != command.TeamID ||
				ownerMembership.Membership.UserID != ownerID || !ownerMembership.Membership.EffectiveAtTime(now) ||
				!ownerMembership.Membership.Role.CanDevelop() {
				return expected(CodeWorkspaceOwnerNotEligible, ErrWorkspaceOwnerNotEligible)
			}
			if projectValue.RepositoryCredentialID != nil {
				store, ok := tx.(projectCredentialStore)
				if !ok {
					return errors.New("project credential store unavailable")
				}
				if _, err := store.FindUsableProjectGitCredential(ctx, command.TeamID, *projectValue.RepositoryCredentialID, projectValue.RepositoryURL, now); err != nil {
					if errors.Is(err, credential.ErrNotFound) {
						return expected("CREDENTIAL_NOT_FOUND", credential.ErrNotFound)
					}
					return err
				}
			}
			username := owner.ResourceUsername
			imageReference := command.ImageReference
			versionID := command.EnvironmentVersionID
			if versionID == nil && imageReference == "" {
				versionID = projectValue.DefaultEnvironmentVersionID
				if versionID == nil {
					return expected(CodeProjectDefaultEnvironmentRequired, ErrProjectDefaultEnvironmentRequired)
				}
			}
			if versionID != nil {
				version, err := resolveEnvironmentVersion(ctx, tx, command.TeamID, *versionID, now)
				if err != nil {
					return err
				}
				imageReference = version.ImageReference
			}
			if username == "" {
				// Resource names remain independent of optional model configuration.
				username = identity.ResourceUsernameForID(owner.ID)
			}
			if command.ModelBindingID != nil {
				if ownerID != actor.UserID || versionID == nil {
					return ErrInvalidCommand
				}
				models, ok := tx.(interface {
					RequireVerifiedModelBinding(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, uuid.UUID, time.Time) error
				})
				if !ok {
					return errors.New("model store unavailable")
				}
				if err := models.RequireVerifiedModelBinding(ctx, command.TeamID, *command.ModelBindingID, ownerID, *versionID, now); err != nil {
					return modelCommandError(err)
				}
			}
			value = workspace.Workspace{
				ID: workspaceID, TeamID: command.TeamID, ProjectID: command.ProjectID, OwnerUserID: ownerID,
				Name: workspaceName(projectValue.Slug, username, workspaceID), Note: command.Note,
				SourceBranch: command.SourceBranch, SourceCommit: command.SourceCommit, WorkBranch: command.WorkBranch,
				ImageReference: imageReference, EnvironmentVersionID: versionID, Status: workspace.StatusRequested, Version: 1, CreatedAt: now, UpdatedAt: now,
				RepositoryCredentialID: projectValue.RepositoryCredentialID,
				ModelBindingID:         command.ModelBindingID,
			}
			return nil
		}, func(tx persistence.CommandStore) error {
			workspaceStore, ok := tx.(WorkspaceCommandStore)
			if !ok {
				return errors.New("workspace command store is unavailable")
			}
			if err := workspaceStore.CreateWorkspace(ctx, value); err != nil {
				switch {
				case errors.Is(err, persistence.ErrWorkspaceNameAlreadyExists):
					return err
				case errors.Is(err, persistence.ErrWorkspaceBranchAlreadyActive):
					return expected(CodeWorkspaceBranchAlreadyActive, ErrWorkspaceBranchAlreadyActive)
				default:
					return err
				}
			}
			if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventWorkspaceRequested, outbox.AggregateTypeWorkspace, value.ID, now)); err != nil {
				return err
			}
			return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
		})
		if errors.Is(createErr, persistence.ErrWorkspaceNameAlreadyExists) {
			continue
		}
		return result, createErr
	}
	return operation.Operation{}, errors.New("could not allocate a unique workspace name")
}

func (s *Service) UpdateWorkspaceNote(ctx context.Context, actor Actor, idempotencyKey string, command UpdateWorkspaceNote) (operation.Operation, error) {
	if err := requireKey(idempotencyKey); err != nil {
		return operation.Operation{}, err
	}
	if err := command.Normalize(); err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	authorizer, ok := s.authorizer.(projectAuthorizer)
	if !ok {
		return operation.Operation{}, authorization.ErrTeamDeveloperRequired
	}
	if err := authorizer.CanCreateProject(ctx, actor, command.TeamID); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(command)
	if err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	now := s.clock.Now().UTC()
	teamID := command.TeamID
	op := newOperation(actor, operation.TypeWorkspaceNoteUpdate, idempotencyKey, payload, hash, &teamID, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		workspaceStore, ok := tx.(WorkspaceCommandStore)
		if !ok {
			return errors.New("workspace command store is unavailable")
		}
		teamValue, err := tx.FindTeam(ctx, command.TeamID)
		if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && teamValue.Status != team.TeamStatusActive) {
			return expected(CodeTeamNotFound, ErrTeamNotFound)
		}
		if err != nil {
			return err
		}
		if err := requireWorkspaceWriter(ctx, workspaceStore, actor, command.TeamID, now); err != nil {
			return err
		}
		value, err := workspaceStore.FindWorkspace(ctx, command.WorkspaceID)
		if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && (value.TeamID != command.TeamID || value.ProjectID != command.ProjectID)) {
			return expected(CodeWorkspaceNotFound, ErrWorkspaceNotFound)
		}
		return err
	}, func(tx persistence.CommandStore) error {
		workspaceStore, ok := tx.(WorkspaceCommandStore)
		if !ok {
			return errors.New("workspace command store is unavailable")
		}
		value, err := workspaceStore.UpdateWorkspaceNote(ctx, command.WorkspaceID, command.ExpectedVersion, command.Note, now)
		if errors.Is(err, persistence.ErrWorkspaceVersionConflict) {
			return expected(CodeConcurrentModification, ErrConcurrentModification)
		}
		if err != nil {
			return err
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventWorkspaceNoteUpdated, outbox.AggregateTypeWorkspace, value.ID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}

func (s *Service) GrantMembership(ctx context.Context, actor Actor, idempotencyKey string, command GrantMembership) (operation.Operation, error) {
	if err := requireKey(idempotencyKey); err != nil {
		return operation.Operation{}, err
	}
	if err := command.Normalize(); err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	if err := s.authorizer.CanManageTeam(ctx, actor, command.TeamID); err != nil {
		return operation.Operation{}, err
	}
	if actor.Scope.ScopeType == scope.ScopeTeam && actor.UserID == command.UserID {
		return operation.Operation{}, authorization.ErrPlatformRoleRequired
	}
	payload, hash, err := payloadAndHash(command)
	if err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	now := s.clock.Now().UTC()
	effectiveAt := command.EffectiveAt
	if effectiveAt.IsZero() {
		effectiveAt = now
	}
	op := newOperation(actor, operation.TypeMembershipGrant, idempotencyKey, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		if err := recheckTeamMembershipAdmin(ctx, tx, actor, command.TeamID, now); err != nil {
			return err
		}
		value, teamErr := tx.FindTeam(ctx, command.TeamID)
		var resolvedTeamID *uuid.UUID
		teamInvalid := errors.Is(teamErr, gorm.ErrRecordNotFound)
		if teamErr != nil && !teamInvalid {
			return teamErr
		}
		if !teamInvalid && !value.Platform && value.Status == team.TeamStatusActive {
			resolvedTeamID = &value.ID
		} else {
			teamInvalid = true
		}

		user, err := tx.FindUser(ctx, command.UserID)
		userMissing := errors.Is(err, identity.ErrUserNotFound)
		if err != nil && !userMissing {
			return err
		}
		var resolvedUserID *uuid.UUID
		if !userMissing {
			resolvedUserID = &user.ID
		}
		if err := tx.UpdateOperationTargets(ctx, op.ID, resolvedTeamID, resolvedUserID, now); err != nil {
			return err
		}
		if teamInvalid {
			return expected(CodeTeamNotFound, ErrTeamNotFound)
		}
		if userMissing {
			return expected(CodeUserNotFound, identity.ErrUserNotFound)
		}
		if !user.IsActive() {
			return expected(CodeUserInactive, ErrUserInactive)
		}
		return nil
	}, func(tx persistence.CommandStore) error {
		if command.ExpiresAt != nil && !command.ExpiresAt.After(effectiveAt) {
			return ErrInvalidCommand
		}
		if command.MembershipID != nil {
			store, ok := tx.(interface {
				FindActiveMembershipForUpdate(context.Context, uuid.UUID, uuid.UUID) (team.Membership, error)
				SetMembershipRoles(context.Context, uuid.UUID, int, team.Role, time.Time) error
			})
			if !ok {
				return errors.New("membership role store unavailable")
			}
			m, err := store.FindActiveMembershipForUpdate(ctx, command.UserID, command.TeamID)
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if err != nil || m.ID != *command.MembershipID || m.Version != command.ExpectedVersion {
				return expected(CodeConcurrentModification, ErrConcurrentModification)
			}
			if err = store.SetMembershipRoles(ctx, m.ID, m.Version, command.Role, now); err != nil {
				return err
			}
			if err = tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventMembershipGranted, outbox.AggregateTypeMembership, m.ID, now)); err != nil {
				return err
			}
			return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
		}
		if _, err := tx.FindActiveMembership(ctx, command.UserID, command.TeamID); err == nil {
			return expected(CodeMembershipAlreadyActive, ErrMembershipAlreadyActive)
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		membership := team.Membership{ID: uuid.New(), TeamID: command.TeamID, UserID: command.UserID, Role: command.Role, Status: team.MembershipStatusActive, EffectiveAt: effectiveAt, ExpiresAt: command.ExpiresAt, Source: "control-plane-command", Version: 1, CreatedAt: now, UpdatedAt: now}
		if err := tx.CreateMembership(ctx, membership); err != nil {
			if errors.Is(err, persistence.ErrMembershipAlreadyActive) {
				return expected(CodeMembershipAlreadyActive, ErrMembershipAlreadyActive)
			}
			return err
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventMembershipGranted, outbox.AggregateTypeMembership, membership.ID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}

func (s *Service) RevokeMembership(ctx context.Context, actor Actor, idempotencyKey string, command RevokeMembership) (operation.Operation, error) {
	if err := requireKey(idempotencyKey); err != nil {
		return operation.Operation{}, err
	}
	if err := command.Validate(); err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	if err := s.authorizer.CanManageTeam(ctx, actor, command.TeamID); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(command)
	if err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeMembershipRevoke, idempotencyKey, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		if err := recheckTeamMembershipAdmin(ctx, tx, actor, command.TeamID, now); err != nil {
			return err
		}
		value, err := tx.FindTeam(ctx, command.TeamID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return expected(CodeTeamNotFound, ErrTeamNotFound)
		}
		if err != nil {
			return err
		}
		if err := tx.UpdateOperationTargets(ctx, op.ID, &value.ID, nil, now); err != nil {
			return err
		}
		if value.Status != team.TeamStatusActive {
			return expected(CodeTeamNotFound, ErrTeamNotFound)
		}
		membership, err := tx.FindActiveOrAnyMembership(ctx, command.MembershipID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return expected(CodeMembershipNotActive, ErrMembershipNotActive)
		}
		if err != nil {
			return err
		}
		if err := tx.UpdateOperationTargets(ctx, op.ID, &value.ID, &membership.UserID, now); err != nil {
			return err
		}
		if value.Platform || membership.TeamID != command.TeamID || membership.Status != team.MembershipStatusActive {
			return expected(CodeMembershipNotActive, ErrMembershipNotActive)
		}
		return nil
	}, func(tx persistence.CommandStore) error {
		membership, err := tx.FindActiveOrAnyMembership(ctx, command.MembershipID)
		if err != nil {
			return err
		}
		if membership.Version != command.ExpectedVersion {
			return expected(CodeConcurrentModification, ErrConcurrentModification)
		}
		if actor.Scope.ScopeType == scope.ScopeTeam && membership.UserID == actor.UserID {
			return authorization.ErrPlatformRoleRequired
		}
		revoked, err := tx.RevokeMembership(ctx, membership.ID, command.ExpectedVersion, now)
		if errors.Is(err, persistence.ErrMembershipVersionConflict) {
			return expected(CodeConcurrentModification, ErrConcurrentModification)
		}
		if err != nil {
			return err
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventMembershipRevoked, outbox.AggregateTypeMembership, revoked.ID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}

func recheckTeamMembershipAdmin(ctx context.Context, tx persistence.CommandStore, actor Actor, teamID uuid.UUID, now time.Time) error {
	if actor.Scope.ScopeType != scope.ScopeTeam {
		return nil
	}
	store, ok := tx.(interface {
		FindActiveMembershipForUpdate(context.Context, uuid.UUID, uuid.UUID) (team.Membership, error)
	})
	if !ok {
		return errors.New("team membership locking unavailable")
	}
	member, err := store.FindActiveMembershipForUpdate(ctx, actor.UserID, teamID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return expected("TEAM_ADMIN_REQUIRED", authorization.ErrTeamAdminRequired)
	}
	if err != nil {
		return err
	}
	if actor.Scope.MembershipID == nil || member.ID != *actor.Scope.MembershipID || !member.Role.Has(team.RoleAdmin) || !member.EffectiveAtTime(now) {
		return expected("TEAM_ADMIN_REQUIRED", authorization.ErrTeamAdminRequired)
	}
	return nil
}

func requireKey(key string) error {
	if strings.TrimSpace(key) == "" {
		return ErrIdempotencyKeyRequired
	}
	return nil
}
func noPreparation(persistence.CommandStore) error { return nil }
func payloadAndHash(command any) ([]byte, [32]byte, error) {
	payload, err := CanonicalPayload(command)
	if err != nil {
		return nil, [32]byte{}, err
	}
	hash, err := CanonicalHash(command)
	return payload, hash, err
}
func expected(code string, err error) error { return persistence.ExpectedFailure(code, err) }
func newOperation(actor Actor, kind operation.Type, key string, payload []byte, hash [32]byte, teamID, targetUserID *uuid.UUID, now time.Time) operation.Operation {
	return operation.Operation{ID: uuid.New(), Type: kind, Status: operation.StatusPending, ActorUserID: actor.UserID, ScopeType: actor.Scope.ScopeType, TeamID: teamID, TargetUserID: targetUserID, RequestID: actor.Scope.RequestID, IdempotencyKey: key, CommandHash: hash, CommandPayload: payload, CreatedAt: now, UpdatedAt: now}
}
func newOutbox(operationID uuid.UUID, eventType outbox.EventType, aggregateType outbox.AggregateType, aggregateID uuid.UUID, now time.Time) outbox.Message {
	payload := []byte(`{"aggregate_id":"` + aggregateID.String() + `"}`)
	return outbox.Message{ID: uuid.New(), OperationID: operationID, EventType: eventType, AggregateType: aggregateType, AggregateID: aggregateID, Payload: payload, Status: outbox.StatusPending, AvailableAt: now, CreatedAt: now, UpdatedAt: now}
}

func workspaceName(projectSlug, username string, id uuid.UUID) string {
	compactID := strings.ReplaceAll(id.String(), "-", "")
	suffix := compactID[len(compactID)-6:]
	projectLimit := 63 - len("rock-") - 1 - len(username) - 1 - len(suffix)
	if len(projectSlug) > projectLimit {
		projectSlug = strings.TrimRight(projectSlug[:projectLimit], "-")
	}
	return "rock-" + projectSlug + "-" + username + "-" + suffix
}

func requireWorkspaceWriter(ctx context.Context, store WorkspaceCommandStore, actor Actor, teamID uuid.UUID, now time.Time) error {
	if actor.Scope.MembershipID == nil {
		return nil
	}
	value, err := store.FindEffectiveMembership(ctx, actor.UserID, teamID, now)
	if errors.Is(err, team.ErrAccessDenied) {
		return expected(CodeTeamDeveloperRequired, authorization.ErrTeamDeveloperRequired)
	}
	if err != nil {
		return err
	}
	role := value.Membership.Role
	if value.Team.ID != teamID || value.Membership.ID != *actor.Scope.MembershipID || value.Membership.UserID != actor.UserID ||
		!role.CanDevelop() {
		return expected(CodeTeamDeveloperRequired, authorization.ErrTeamDeveloperRequired)
	}
	return nil
}
