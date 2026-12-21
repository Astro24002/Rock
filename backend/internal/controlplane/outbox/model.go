package outbox

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

type EventType string

const EventDeploymentRequested EventType = "deployment.requested"

const (
	EventSystemArgoConfigured                 EventType = "system.argo.configured"
	EventProjectCIConfigured                  EventType = "project.ci.configured"
	EventProjectCIRequested                   EventType = "project.ci.requested"
	EventArtifactDiscovered                   EventType = "artifact.discovered"
	EventProjectCICancelRequested             EventType = "project.ci.cancel_requested"
	EventUserCreated                          EventType = "user.created"
	EventDeploymentKeyCreated                 EventType = "deployment_key.created"
	EventDeploymentKeyRevoked                 EventType = "deployment_key.revoked"
	EventModelProviderCreated                 EventType = "model_provider.created"
	EventModelBindingCreated                  EventType = "model_binding.created"
	EventModelCheckRequested                  EventType = "model_check.requested"
	EventEnvironmentBuildRequested            EventType = "environment_build.requested"
	EventCredentialRegistered                 EventType = "credential.registered"
	EventProjectRepositoryCredentialUpdated   EventType = "project.repository_credential_updated"
	EventCredentialRevoked                    EventType = "credential.revoked"
	EventEnvironmentCheckRequested            EventType = "environment_check.requested"
	EventSSHKeyRegistered                     EventType = "ssh_key.registered"
	EventSSHKeyRevoked                        EventType = "ssh_key.revoked"
	EventTeamCreated                          EventType = "team.created"
	EventMembershipGranted                    EventType = "membership.granted"
	EventMembershipRevoked                    EventType = "membership.revoked"
	EventProjectCreated                       EventType = "project.created"
	EventProjectDefaultEnvironmentUpdated     EventType = "project.default_environment_updated"
	EventWorkspaceRequested                   EventType = "workspace.requested"
	EventWorkspacePauseRequested              EventType = "workspace.pause_requested"
	EventWorkspaceResumeRequested             EventType = "workspace.resume_requested"
	EventWorkspaceRecycleRequested            EventType = "workspace.recycle_requested"
	EventWorkspaceNoteUpdated                 EventType = "workspace.note_updated"
	EventDevelopmentEnvironmentCreated        EventType = "development_environment.created"
	EventDevelopmentEnvironmentVersionCreated EventType = "development_environment.version_created"
)

const (
	EventTypeTeamCreated       = EventTeamCreated
	EventTypeMembershipGranted = EventMembershipGranted
	EventTypeMembershipRevoked = EventMembershipRevoked
)

func (e EventType) Valid() bool {
	if e == EventSystemArgoConfigured || e == EventDeploymentRequested {
		return true
	}
	if e == EventProjectCIConfigured || e == EventProjectCIRequested || e == EventProjectCICancelRequested || e == EventArtifactDiscovered {
		return true
	}
	if e == EventUserCreated || e == EventDeploymentKeyCreated || e == EventDeploymentKeyRevoked {
		return true
	}
	if e == EventModelProviderCreated || e == EventModelBindingCreated || e == EventModelCheckRequested {
		return true
	}
	if e == EventProjectRepositoryCredentialUpdated || e == EventCredentialRegistered || e == EventCredentialRevoked || e == EventEnvironmentBuildRequested || e == EventEnvironmentCheckRequested || e == EventSSHKeyRegistered || e == EventSSHKeyRevoked {
		return true
	}
	return e == EventTeamCreated || e == EventMembershipGranted || e == EventMembershipRevoked || e == EventProjectCreated || e == EventProjectDefaultEnvironmentUpdated || e == EventWorkspaceRequested || e == EventWorkspacePauseRequested || e == EventWorkspaceResumeRequested || e == EventWorkspaceRecycleRequested || e == EventWorkspaceNoteUpdated || e == EventDevelopmentEnvironmentCreated || e == EventDevelopmentEnvironmentVersionCreated
}

type AggregateType string

const AggregateTypeDeployment AggregateType = "deployment"

const (
	AggregateTypeSystemConfig                  AggregateType = "system_config"
	AggregateTypeProjectCI                     AggregateType = "project_ci"
	AggregateTypeUser                          AggregateType = "user"
	AggregateTypeDeploymentKey                 AggregateType = "deployment_key"
	AggregateTypeModelProvider                 AggregateType = "model_provider"
	AggregateTypeModelBinding                  AggregateType = "model_binding"
	AggregateTypeModelCheck                    AggregateType = "model_check"
	AggregateTypeEnvironmentBuild              AggregateType = "environment_build"
	AggregateTypeCredential                    AggregateType = "credential"
	AggregateTypeEnvironmentCheck              AggregateType = "environment_check"
	AggregateTypeSSHKey                        AggregateType = "ssh_key"
	AggregateTypeTeam                          AggregateType = "team"
	AggregateTypeMembership                    AggregateType = "membership"
	AggregateTypeProject                       AggregateType = "project"
	AggregateTypeWorkspace                     AggregateType = "workspace"
	AggregateTypeDevelopmentEnvironment        AggregateType = "dev_environment"
	AggregateTypeDevelopmentEnvironmentVersion AggregateType = "dev_env_version"
)

const (
	AggregateTeam       = AggregateTypeTeam
	AggregateMembership = AggregateTypeMembership
	AggregateProject    = AggregateTypeProject
)

func (a AggregateType) Valid() bool {
	if a == AggregateTypeSystemConfig || a == AggregateTypeDeployment {
		return true
	}
	if a == AggregateTypeProjectCI {
		return true
	}
	if a == AggregateTypeUser || a == AggregateTypeDeploymentKey {
		return true
	}
	if a == AggregateTypeModelProvider || a == AggregateTypeModelBinding || a == AggregateTypeModelCheck {
		return true
	}
	if a == AggregateTypeCredential || a == AggregateTypeEnvironmentBuild || a == AggregateTypeEnvironmentCheck {
		return true
	}
	if a == AggregateTypeSSHKey {
		return true
	}
	return a == AggregateTypeTeam || a == AggregateTypeMembership || a == AggregateTypeProject || a == AggregateTypeWorkspace || a == AggregateTypeDevelopmentEnvironment || a == AggregateTypeDevelopmentEnvironmentVersion
}

type Status string

const (
	StatusPending    Status = "pending"
	StatusProcessing Status = "processing"
	StatusPublished  Status = "published"
	StatusFailed     Status = "failed"
)

func (s Status) Valid() bool {
	return s == StatusPending || s == StatusProcessing || s == StatusPublished || s == StatusFailed
}

type Message struct {
	ID            uuid.UUID
	OperationID   uuid.UUID
	EventType     EventType
	AggregateType AggregateType
	AggregateID   uuid.UUID
	Payload       []byte
	Status        Status
	Attempts      int
	AvailableAt   time.Time
	LastError     string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (m Message) Validate() error {
	if (m.EventType == EventDeploymentRequested) != (m.AggregateType == AggregateTypeDeployment) {
		return errors.New("event aggregate mismatch")
	}
	if m.EventType == EventArtifactDiscovered && m.AggregateType != AggregateTypeProjectCI {
		return errors.New("event aggregate mismatch")
	}
	if (m.EventType == EventDeploymentKeyCreated || m.EventType == EventDeploymentKeyRevoked) && m.AggregateType != AggregateTypeDeploymentKey {
		return errors.New("event aggregate mismatch")
	}
	if (m.EventType == EventModelProviderCreated && m.AggregateType != AggregateTypeModelProvider) || (m.EventType == EventModelBindingCreated && m.AggregateType != AggregateTypeModelBinding) || (m.EventType == EventModelCheckRequested && m.AggregateType != AggregateTypeModelCheck) {
		return errors.New("event aggregate mismatch")
	}
	if (m.EventType == EventSSHKeyRegistered || m.EventType == EventSSHKeyRevoked) && m.AggregateType != AggregateTypeSSHKey {
		return errors.New("event aggregate mismatch")
	}
	if m.ID == uuid.Nil || m.OperationID == uuid.Nil || m.AggregateID == uuid.Nil || !m.EventType.Valid() || !m.AggregateType.Valid() || len(m.Payload) == 0 {
		return errors.New("outbox message identity is invalid")
	}
	if m.Status != "" && !m.Status.Valid() {
		return errors.New("outbox status is invalid")
	}
	if m.Attempts < 0 || (!m.AvailableAt.IsZero() && m.AvailableAt.Location() != time.UTC) {
		return errors.New("outbox retry state is invalid")
	}
	if (m.EventType == EventTeamCreated && m.AggregateType != AggregateTypeTeam) ||
		((m.EventType == EventMembershipGranted || m.EventType == EventMembershipRevoked) && m.AggregateType != AggregateTypeMembership) ||
		((m.EventType == EventProjectCreated || m.EventType == EventProjectDefaultEnvironmentUpdated) && m.AggregateType != AggregateTypeProject) ||
		((m.EventType == EventWorkspaceRequested || m.EventType == EventWorkspacePauseRequested || m.EventType == EventWorkspaceResumeRequested || m.EventType == EventWorkspaceRecycleRequested || m.EventType == EventWorkspaceNoteUpdated) && m.AggregateType != AggregateTypeWorkspace) ||
		(m.EventType == EventDevelopmentEnvironmentCreated && m.AggregateType != AggregateTypeDevelopmentEnvironment) ||
		(m.EventType == EventDevelopmentEnvironmentVersionCreated && m.AggregateType != AggregateTypeDevelopmentEnvironmentVersion) {
		return errors.New("event aggregate mismatch")
	}
	return nil
}
