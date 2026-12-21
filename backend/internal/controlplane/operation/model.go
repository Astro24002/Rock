package operation

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/scope"
)

type Type string

type ScopeType = scope.ScopeType

const (
	TypeSystemArgoConfigure Type = "system.argo.configure"
	TypeProjectCIConfigure  Type = "project.ci.configure"
	TypeProjectCIRun        Type = "project.ci.run"
	TypeArtifactVerify      Type = "artifact.verify"
	TypeDeploymentVerify    Type = "deployment.verify"
	TypePromotionApproval   Type = "promotion.approval"
	TypeApplicationSave     Type = "application.save"
	TypeReleaseCreate       Type = "release.create"
	TypeBindingConfigure    Type = "binding.configure"
	TypeDeploymentRequest   Type = "deployment.request"
	TypeProjectCICancel     Type = "project.ci.cancel"
	TypeUserCreate          Type = "user.create"
	TypeDeploymentKeyCreate Type = "deployment_key.create"
	TypeDeploymentKeyRevoke Type = "deployment_key.revoke"
	TypeModelProviderCreate Type = "model_provider.create"
	TypeModelBindingCreate  Type = "model_binding.create"
	TypeModelBindingCheck   Type = "model_binding.check"
	ScopeTeam                    = scope.ScopeTeam
	ScopePlatform                = scope.ScopePlatform
)

const (
	TypeEnvironmentVersionBuild             Type = "development_environment.version.build"
	TypeCredentialRegister                  Type = "credential.register"
	TypeProjectRepositoryCredentialUpdate   Type = "project.repository_credential.update"
	TypeCredentialRevoke                    Type = "credential.revoke"
	TypeEnvironmentVersionCheck             Type = "development_environment.version.check"
	TypeSSHKeyRegister                      Type = "ssh_key.register"
	TypeSSHKeyRevoke                        Type = "ssh_key.revoke"
	TypeTeamCreate                          Type = "team.create"
	TypeMembershipGrant                     Type = "membership.grant"
	TypeMembershipRevoke                    Type = "membership.revoke"
	TypeProjectCreate                       Type = "project.create"
	TypeProjectDefaultEnvironmentUpdate     Type = "project.default_environment.update"
	TypeWorkspaceCreate                     Type = "workspace.create"
	TypeWorkspaceNoteUpdate                 Type = "workspace.note.update"
	TypeWorkspaceProvisionRetry             Type = "workspace.provision.retry"
	TypeWorkspacePause                      Type = "workspace.pause"
	TypeWorkspaceResume                     Type = "workspace.resume"
	TypeWorkspaceRecycle                    Type = "workspace.recycle"
	TypeDevelopmentEnvironmentCreate        Type = "development_environment.create"
	TypeDevelopmentEnvironmentVersionCreate Type = "development_environment.version.create"
)

const (
	OperationTypeTeamCreate       = TypeTeamCreate
	OperationTypeMembershipGrant  = TypeMembershipGrant
	OperationTypeMembershipRevoke = TypeMembershipRevoke
	OperationTypeProjectCreate    = TypeProjectCreate
	OperationTypeWorkspaceCreate  = TypeWorkspaceCreate
)

func (t Type) Valid() bool {
	if t == TypeReleaseCreate || t == TypeBindingConfigure || t == TypeDeploymentRequest || t == TypePromotionApproval {
		return true
	}
	if t == TypeSystemArgoConfigure {
		return true
	}
	if t == TypeProjectCIConfigure || t == TypeProjectCIRun || t == TypeProjectCICancel || t == TypeArtifactVerify || t == TypeDeploymentVerify || t == TypeApplicationSave {
		return true
	}
	if t == TypeUserCreate || t == TypeDeploymentKeyCreate || t == TypeDeploymentKeyRevoke {
		return true
	}
	if t == TypeModelProviderCreate || t == TypeModelBindingCreate || t == TypeModelBindingCheck {
		return true
	}
	if t == TypeProjectRepositoryCredentialUpdate || t == TypeCredentialRegister || t == TypeCredentialRevoke || t == TypeEnvironmentVersionBuild || t == TypeEnvironmentVersionCheck || t == TypeSSHKeyRegister || t == TypeSSHKeyRevoke {
		return true
	}
	return t == TypeTeamCreate || t == TypeMembershipGrant || t == TypeMembershipRevoke || t == TypeProjectCreate || t == TypeProjectDefaultEnvironmentUpdate || t == TypeWorkspaceCreate || t == TypeWorkspaceProvisionRetry || t == TypeWorkspacePause || t == TypeWorkspaceResume || t == TypeWorkspaceRecycle || t == TypeWorkspaceNoteUpdate || t == TypeDevelopmentEnvironmentCreate || t == TypeDevelopmentEnvironmentVersionCreate
}

type Status string

const (
	StatusPending   Status = "pending"
	StatusSucceeded Status = "succeeded"
	StatusFailed    Status = "failed"
)

const (
	OperationStatusPending   = StatusPending
	OperationStatusSucceeded = StatusSucceeded
	OperationStatusFailed    = StatusFailed
)

func (s Status) Valid() bool { return s == StatusPending || s == StatusSucceeded || s == StatusFailed }

// Input is the validated command identity and canonical payload used for hashing.
type Input struct {
	Type        Type
	ActorUserID uuid.UUID
	ScopeType   scope.ScopeType
	// TeamID and TargetUserID are resolved foreign-key references. Successful
	// membership and workspace creation operations require both references.
	TeamID         *uuid.UUID
	TargetUserID   *uuid.UUID
	RequestID      string
	IdempotencyKey string
	CommandHash    [32]byte
	CommandPayload []byte
}

type Operation struct {
	ID          uuid.UUID
	Type        Type
	Status      Status
	ActorUserID uuid.UUID
	ScopeType   scope.ScopeType
	// TeamID and TargetUserID are resolved foreign-key references. Successful
	// membership and workspace creation operations require both references.
	TeamID         *uuid.UUID
	TargetUserID   *uuid.UUID
	RequestID      string
	IdempotencyKey string
	CommandHash    [32]byte
	CommandPayload []byte
	ErrorCode      string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (o Operation) Validate() error {
	if o.ID == uuid.Nil || !o.Type.Valid() || !o.Status.Valid() || o.ActorUserID == uuid.Nil {
		return errors.New("operation identity is invalid")
	}
	if o.ScopeType != scope.ScopePlatform && o.ScopeType != scope.ScopeTeam {
		return errors.New("operation scope is invalid")
	}
	if o.RequestID == "" || o.IdempotencyKey == "" || len(o.CommandPayload) == 0 || o.CommandHash == [32]byte{} {
		return errors.New("operation correlation data is incomplete")
	}
	if o.CreatedAt.IsZero() || o.UpdatedAt.IsZero() || o.CreatedAt.Location() != time.UTC || o.UpdatedAt.Location() != time.UTC {
		return errors.New("operation timestamps must be UTC")
	}
	if o.Status == StatusFailed && o.ErrorCode == "" {
		return errors.New("failed operation requires an error code")
	}
	if o.Status != StatusFailed && o.ErrorCode != "" {
		return errors.New("error code only applies to failed operations")
	}
	switch o.Type {
	case TypeCredentialRegister, TypeCredentialRevoke, TypeModelProviderCreate, TypeModelBindingCreate, TypeModelBindingCheck:
		if o.TargetUserID != nil || (o.TeamID != nil && *o.TeamID == uuid.Nil) || (o.Status == StatusSucceeded && o.TeamID == nil) {
			return errors.New("credential operation requires a team")
		}
	case TypeSSHKeyRegister, TypeSSHKeyRevoke:
		if o.ScopeType != scope.ScopePlatform || o.TeamID != nil || o.TargetUserID == nil || *o.TargetUserID != o.ActorUserID {
			return errors.New("SSH key operation must target its actor")
		}
	case TypeDevelopmentEnvironmentCreate, TypeDevelopmentEnvironmentVersionCreate, TypeEnvironmentVersionCheck, TypeEnvironmentVersionBuild:
		if o.TargetUserID != nil || (o.TeamID != nil && *o.TeamID == uuid.Nil) || (o.ScopeType == scope.ScopeTeam && o.Status == StatusSucceeded && o.TeamID == nil) {
			return errors.New("development environment operation has invalid targets")
		}
	case TypeTeamCreate:
		if o.ScopeType != scope.ScopePlatform || o.TeamID != nil || o.TargetUserID != nil {
			return errors.New("team creation operation has invalid scope or targets")
		}
	case TypeMembershipGrant, TypeMembershipRevoke:
		if o.TeamID != nil && *o.TeamID == uuid.Nil {
			return errors.New("membership operation team is invalid")
		}
		if o.TargetUserID != nil && *o.TargetUserID == uuid.Nil {
			return errors.New("membership operation target user is invalid")
		}
		if o.Status == StatusSucceeded && (o.TeamID == nil || o.TargetUserID == nil) {
			return errors.New("successful membership operation requires team and target user")
		}
	case TypeProjectCreate, TypeProjectDefaultEnvironmentUpdate, TypeProjectRepositoryCredentialUpdate:
		if (o.TeamID != nil && *o.TeamID == uuid.Nil) || o.TargetUserID != nil || (o.Status == StatusSucceeded && o.TeamID == nil) {
			return errors.New("project creation operation has invalid team or user target")
		}
	case TypeWorkspaceCreate:
		if (o.ScopeType != scope.ScopeTeam && o.ScopeType != scope.ScopePlatform) || (o.TeamID != nil && *o.TeamID == uuid.Nil) ||
			(o.TargetUserID != nil && *o.TargetUserID == uuid.Nil) || (o.Status == StatusSucceeded && (o.TeamID == nil || o.TargetUserID == nil)) {
			return errors.New("workspace creation operation has invalid team or owner target")
		}
	case TypeWorkspaceNoteUpdate, TypeWorkspaceProvisionRetry, TypeWorkspacePause, TypeWorkspaceResume, TypeWorkspaceRecycle:
		if (o.ScopeType != scope.ScopeTeam && o.ScopeType != scope.ScopePlatform) || (o.TeamID != nil && *o.TeamID == uuid.Nil) || o.TargetUserID != nil || (o.Status == StatusSucceeded && o.TeamID == nil) {
			return errors.New("workspace operation has invalid team or user target")
		}
	}
	return nil
}

func (o Operation) String() string { return fmt.Sprintf("operation %s", o.ID) }
