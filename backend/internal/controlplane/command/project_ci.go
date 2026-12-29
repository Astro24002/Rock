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
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/team"
)

type ConfigureProjectCI struct {
	SecretMode      string            `json:"secret_mode,omitempty"`
	RegistryKey     string            `json:"registry_key,omitempty"`
	Environment     map[string]string `json:"environment_parameters,omitempty"`
	TeamID          uuid.UUID         `json:"team_id"`
	ProjectID       uuid.UUID         `json:"project_id"`
	ExpectedVersion int               `json:"expected_version"`
	Template        string            `json:"workflow_template"`
	Enabled         bool              `json:"enabled"`
}
type RunProjectCI struct {
	BuildPlan         *projectci.PlanSelection     `json:"build_plan,omitempty"`
	Dockerfile        *projectci.DockerfileRequest `json:"dockerfile,omitempty"`
	Parameters        map[string]string            `json:"parameters,omitempty"`
	DefinitionVersion int                          `json:"definition_version,omitempty"`
	TeamID            uuid.UUID                    `json:"team_id"`
	ProjectID         uuid.UUID                    `json:"project_id"`
	Branch            string                       `json:"branch"`
	Commit            string                       `json:"commit"`
}
type CancelProjectCI struct {
	TeamID    uuid.UUID `json:"team_id"`
	ProjectID uuid.UUID `json:"project_id"`
	RunID     uuid.UUID `json:"run_id"`
}
type projectCICommandStore interface {
	projectci.SecretRefReader
	CIRegistryNamespace(context.Context, uuid.UUID) (string, error)
	WorkflowDefinition(context.Context, uuid.UUID, string) (projectci.WorkflowDefinition, error)
	FindTeamRegistry(context.Context, uuid.UUID, string) (*projectci.TeamRegistry, error)
	FindSystemArgoConfig(context.Context) (*projectci.ServerConfig, error)
	FindProject(context.Context, uuid.UUID) (project.Project, error)
	FindProjectCIConfig(context.Context, uuid.UUID) (*projectci.Config, error)
	SaveProjectCIConfig(context.Context, projectci.Config, int) error
	FindUsableArgoCredential(context.Context, uuid.UUID, uuid.UUID, string, time.Time) (credential.Metadata, error)
	ResolveLocalRepositoryCommit(context.Context, project.Project, string, string) (string, error)
	CreateProjectCIRun(context.Context, projectci.Run) error
	FindProjectCIRun(context.Context, uuid.UUID) (projectci.Run, error)
	CancelProjectCIRun(context.Context, uuid.UUID, time.Time) error
}

func prepareProjectCI(ctx context.Context, tx persistence.CommandStore, actor Actor, teamID, projectID, opID uuid.UUID, now time.Time) (projectCICommandStore, project.Project, bool, error) {
	admin, err := prepareDelivery(ctx, tx, actor, teamID, opID, now)
	if err != nil {
		return nil, project.Project{}, false, err
	}
	store, ok := tx.(projectCICommandStore)
	if !ok {
		return nil, project.Project{}, false, errors.New("project CI store unavailable")
	}
	p, err := store.FindProject(ctx, projectID)
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && (p.TeamID != teamID || p.Status != project.StatusActive)) {
		return nil, p, false, expected(CodeProjectNotFound, ErrProjectNotFound)
	}
	if err == nil && p.SourceKind() != project.SourceGit {
		return nil, p, false, ErrInvalidCommand
	}
	return store, p, admin, err
}

func (s *Service) ConfigureProjectCI(ctx context.Context, actor Actor, key string, input ConfigureProjectCI) (operation.Operation, error) {
	if requireKey(key) != nil {
		return operation.Operation{}, ErrIdempotencyKeyRequired
	}
	input.Template = strings.TrimSpace(input.Template)
	if input.TeamID == uuid.Nil || input.ProjectID == uuid.Nil || input.ExpectedVersion < 0 || !projectci.ValidProjectEnvironment(input.Environment) || ((input.Enabled || input.Template != "") && !projectci.ValidCIReference(input.Template)) {
		return operation.Operation{}, ErrInvalidCommand
	}
	if input.Enabled && input.Environment["build-script-relative-path"] == "" {
		return operation.Operation{}, ErrInvalidCommand
	}
	config := projectci.Config{TeamID: input.TeamID, ProjectID: input.ProjectID, Version: input.ExpectedVersion + 1, Template: input.Template, Enabled: input.Enabled, UpdatedAt: s.clock.Now().UTC()}
	config.RegistryKey = projectci.RegistryKey(input.RegistryKey)
	config.Environment = input.Environment
	config.SecretMode = input.SecretMode
	if actor.Scope.MembershipRole == nil || !actor.Scope.MembershipRole.Has(team.RoleAdmin) {
		// Developers may select team references, never arbitrary namespace secrets.
		config.SecretMode = "team"
	}
	if err := s.authorizeEnvironmentCommand(ctx, actor, input.TeamID); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(input)
	if err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeProjectCIConfigure, key, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		store, _, _, err := prepareProjectCI(ctx, tx, actor, input.TeamID, input.ProjectID, op.ID, now)
		if err != nil {
			return err
		}
		if !actor.Scope.MembershipRole.CanDevelop() {
			return expected(CodeTeamDeveloperRequired, authorization.ErrTeamDeveloperRequired)
		}
		if name, local := projectci.TeamTemplateName(input.Template); local {
			if _, e := store.WorkflowDefinition(ctx, input.TeamID, name); e != nil {
				return e
			}
		}
		server, err := store.FindSystemArgoConfig(ctx)
		if err != nil {
			return err
		}
		if server == nil || !server.Enabled || !server.HasToken {
			return expected("ARGO_NOT_CONFIGURED", projectci.ErrNotConfigured)
		}
		if config.Enabled || config.RegistryKey != "default" {
			r, e := store.FindTeamRegistry(ctx, input.TeamID, config.RegistryKey)
			if e != nil {
				return e
			}
			if !r.IsImage() {
				return ErrInvalidCommand
			}
		}
		config.ServerURL, config.Namespace, config.PlatformVersion = server.ServerURL, server.Namespace, server.Version
		return projectci.ValidateSecretRefs(ctx, store, input.TeamID, config.Environment, config.SecretMode)
	}, func(tx persistence.CommandStore) error {
		if err := tx.(projectCICommandStore).SaveProjectCIConfig(ctx, config, input.ExpectedVersion); err != nil {
			if errors.Is(err, projectci.ErrConflict) {
				return expected(CodeConcurrentModification, ErrConcurrentModification)
			}
			return err
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventProjectCIConfigured, outbox.AggregateTypeProject, input.ProjectID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}

type SaveBuildPlan struct {
	projectci.PlanFields
	TeamID          uuid.UUID `json:"team_id"`
	ProjectID       uuid.UUID `json:"project_id"`
	PlanID          uuid.UUID `json:"plan_id"`
	ExpectedVersion int       `json:"expected_version"`
}

func (s *Service) SaveBuildPlan(ctx context.Context, actor Actor, key string, input SaveBuildPlan) (operation.Operation, error) {
	if requireKey(key) != nil {
		return operation.Operation{}, ErrIdempotencyKeyRequired
	}
	input.Name = strings.TrimSpace(input.Name)
	if input.TeamID == uuid.Nil || !projectci.BuildEnabled(input.ProjectID) || !input.Valid() || input.ExpectedVersion < 0 || (input.PlanID == uuid.Nil) != (input.ExpectedVersion == 0) {
		return operation.Operation{}, ErrInvalidCommand
	}
	if err := s.authorizeEnvironmentCommand(ctx, actor, input.TeamID); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(input)
	if err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeProjectCIConfigure, key, payload, hash, nil, nil, now)
	var p project.Project
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		_, p, _, err = prepareProjectCI(ctx, tx, actor, input.TeamID, input.ProjectID, op.ID, now)
		if err != nil {
			return err
		}
		if actor.Scope.MembershipRole == nil || !actor.Scope.MembershipRole.CanDevelop() {
			return authorization.ErrTeamDeveloperRequired
		}
		return nil
	}, func(tx persistence.CommandStore) error {
		store, ok := tx.(interface {
			SaveBuildPlan(context.Context, project.Project, uuid.UUID, uuid.UUID, int, projectci.PlanFields, time.Time) error
		})
		if !ok {
			return projectci.ErrNotConfigured
		}
		if err := store.SaveBuildPlan(ctx, p, input.PlanID, op.ID, input.ExpectedVersion, input.PlanFields, now); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}

func (s *Service) RunProjectCI(ctx context.Context, actor Actor, key string, input RunProjectCI) (operation.Operation, error) {
	if requireKey(key) != nil {
		return operation.Operation{}, ErrIdempotencyKeyRequired
	}
	if input.TeamID == uuid.Nil || input.ProjectID == uuid.Nil || len(input.Branch) == 0 || len(input.Branch) > 255 || !projectci.ValidCommit(input.Commit) {
		return operation.Operation{}, ErrInvalidCommand
	}
	if err := s.authorizeDelivery(ctx, actor, input.TeamID); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(input)
	if err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeProjectCIRun, key, payload, hash, nil, nil, now)
	var run projectci.Run
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		store, p, _, err := prepareProjectCI(ctx, tx, actor, input.TeamID, input.ProjectID, op.ID, now)
		if err != nil {
			return err
		}
		if input.Dockerfile != nil || input.BuildPlan != nil {
			if (input.Dockerfile != nil && input.BuildPlan != nil) || actor.Scope.MembershipRole == nil || !actor.Scope.MembershipRole.CanDevelop() || input.DefinitionVersion != 0 || len(input.Parameters) != 0 || !projectci.BuildEnabled(p.ID) {
				return ErrInvalidCommand
			}
			resolved := input.Commit
			if input.BuildPlan == nil || input.BuildPlan.SnapshotID == "" {
				resolved, err = store.ResolveLocalRepositoryCommit(ctx, p, input.Branch, input.Commit)
				if err != nil || resolved != input.Commit {
					return expected("CI_COMMIT_NOT_SYNCED", projectci.ErrInvalid)
				}
			}
			builder, ok := tx.(interface {
				DockerfileConfig(context.Context, project.Project, uuid.UUID, string, projectci.DockerfileRequest) (projectci.Config, error)
				PlanConfig(context.Context, project.Project, uuid.UUID, string, string, projectci.PlanSelection) (projectci.Config, error)
			})
			if !ok {
				return projectci.ErrNotConfigured
			}
			var cfg projectci.Config
			if input.BuildPlan != nil {
				cfg, err = builder.PlanConfig(ctx, p, op.ID, input.Branch, resolved, *input.BuildPlan)
			} else {
				cfg, err = builder.DockerfileConfig(ctx, p, op.ID, resolved, *input.Dockerfile)
			}
			if err != nil {
				return err
			}
			run = projectci.Run{ID: op.ID, TeamID: p.TeamID, ProjectID: p.ID, RequestedBy: actor.UserID, RepositoryURL: p.RepositoryURL, Branch: input.Branch, Commit: resolved, Configuration: cfg, WorkflowName: projectci.WorkflowName(op.ID), CreatedAt: now, UpdatedAt: now, Result: projectci.Result{Status: "pending", Steps: []projectci.Step{}}}
			return nil
		}
		config, err := store.FindProjectCIConfig(ctx, p.ID)
		if err != nil {
			return err
		}
		if config == nil || !config.Enabled || config.PlatformVersion == 0 || !projectci.ValidCIReference(config.Template) {
			return expected("CI_NOT_CONFIGURED", projectci.ErrNotConfigured)
		}
		server, err := store.FindSystemArgoConfig(ctx)
		if err != nil {
			return err
		}
		if server == nil || !server.Enabled || !server.HasToken {
			return expected("ARGO_NOT_CONFIGURED", projectci.ErrNotConfigured)
		}
		copy := *config
		if err := projectci.ValidateSecretRefs(ctx, store, p.TeamID, copy.Environment, copy.SecretMode); err != nil {
			return err
		}
		name, _ := projectci.TeamTemplateName(copy.Template)
		d, err := store.WorkflowDefinition(ctx, input.TeamID, name)
		if err != nil {
			return err
		}
		if input.DefinitionVersion != d.Version {
			return expected(CodeConcurrentModification, ErrConcurrentModification)
		}
		if err := d.Bind(&copy, input.Parameters, true); err != nil {
			return err
		}
		registry, err := store.FindTeamRegistry(ctx, p.TeamID, copy.RegistryKey)
		if err != nil {
			return err
		}
		if !registry.IsImage() || copy.Environment["build-script-relative-path"] == "" {
			return expected("CI_NOT_CONFIGURED", projectci.ErrNotConfigured)
		}
		namespace, err := store.CIRegistryNamespace(ctx, p.TeamID)
		if err != nil {
			return err
		}
		projectci.ApplyTeamRegistry(&copy, registry, namespace)
		copy.ServerURL, copy.Namespace, copy.PlatformVersion = server.ServerURL, server.Namespace, server.Version
		config = &copy
		resolved, err := store.ResolveLocalRepositoryCommit(ctx, p, input.Branch, input.Commit)
		if err != nil {
			return err
		}
		if !projectci.ValidCommit(resolved) {
			return expected("CI_COMMIT_NOT_SYNCED", projectci.ErrInvalid)
		}
		run = projectci.Run{ID: op.ID, TeamID: input.TeamID, ProjectID: input.ProjectID, RequestedBy: actor.UserID, RepositoryURL: p.RepositoryURL, Branch: input.Branch, Commit: resolved, Configuration: *config, WorkflowName: projectci.WorkflowName(op.ID), CreatedAt: now, UpdatedAt: now, Result: projectci.Result{Status: "pending", Steps: []projectci.Step{}}}
		return nil
	}, func(tx persistence.CommandStore) error {
		if err := tx.(projectCICommandStore).CreateProjectCIRun(ctx, run); err != nil {
			return err
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventProjectCIRequested, outbox.AggregateTypeProjectCI, run.ID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}

func (s *Service) CancelProjectCI(ctx context.Context, actor Actor, key string, input CancelProjectCI) (operation.Operation, error) {
	if requireKey(key) != nil {
		return operation.Operation{}, ErrIdempotencyKeyRequired
	}
	if input.TeamID == uuid.Nil || input.ProjectID == uuid.Nil || input.RunID == uuid.Nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	if err := s.authorizeDelivery(ctx, actor, input.TeamID); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(input)
	if err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeProjectCICancel, key, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		store, _, _, err := prepareProjectCI(ctx, tx, actor, input.TeamID, input.ProjectID, op.ID, now)
		if err != nil {
			return err
		}
		run, err := store.FindProjectCIRun(ctx, input.RunID)
		if errors.Is(err, projectci.ErrNotFound) || (err == nil && (run.TeamID != input.TeamID || run.ProjectID != input.ProjectID)) {
			return expected("CI_RUN_NOT_FOUND", projectci.ErrNotFound)
		}
		if err != nil {
			return err
		}
		if run.Terminal() {
			return expected(CodeConcurrentModification, ErrConcurrentModification)
		}
		return nil
	}, func(tx persistence.CommandStore) error {
		if err := tx.(projectCICommandStore).CancelProjectCIRun(ctx, input.RunID, now); err != nil {
			return err
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventProjectCICancelRequested, outbox.AggregateTypeProjectCI, input.RunID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}
