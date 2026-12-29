package command

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/team"
)

var slugPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
var branchPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,254}$`)
var repositoryPathSegmentPattern = regexp.MustCompile(`^[A-Za-z0-9._~-]+$`)
var commitPattern = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
var imageDigestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
var imageReferencePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]*$`)

type CreateTeam struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
	Note string `json:"note,omitempty"`
}

func (c *CreateTeam) Normalize() error {
	c.Slug = strings.ToLower(strings.TrimSpace(c.Slug))
	c.Name = strings.TrimSpace(c.Name)
	if c.Slug == "" {
		c.Slug = strings.ToLower(c.Name)
	}
	c.Note = strings.TrimSpace(c.Note)
	return c.Validate()
}
func (c CreateTeam) Validate() error {
	if len(c.Slug) > 16 || !slugPattern.MatchString(c.Slug) || !team.ValidProfile(c.Name, c.Note) {
		return errors.New("invalid create team command")
	}
	return nil
}

type CreateProject struct {
	TeamID        uuid.UUID `json:"team_id"`
	Slug          string    `json:"slug"`
	Name          string    `json:"name"`
	Description   string    `json:"description"`
	RepositoryURL string    `json:"repository_url"`
	DefaultBranch string    `json:"default_branch"`
}

type CreateWorkspace struct {
	ModelBindingID           *uuid.UUID `json:"model_binding_id,omitempty"`
	AuthorizeModelCredential bool       `json:"authorize_model_credential,omitempty"`
	TeamID                   uuid.UUID  `json:"team_id"`
	ProjectID                uuid.UUID  `json:"project_id"`
	OwnerUserID              *uuid.UUID `json:"owner_user_id,omitempty"`
	EnvironmentVersionID     *uuid.UUID `json:"environment_version_id,omitempty"`
	SourceBranch             string     `json:"source_branch"`
	SourceCommit             string     `json:"source_commit"`
	WorkBranch               string     `json:"work_branch"`
	ImageReference           string     `json:"image_reference,omitempty"`
	Note                     string     `json:"note"`
}

func (c *CreateWorkspace) Normalize() error {
	c.SourceBranch = strings.TrimSpace(c.SourceBranch)
	c.SourceCommit = strings.ToLower(strings.TrimSpace(c.SourceCommit))
	c.WorkBranch = strings.TrimSpace(c.WorkBranch)
	c.ImageReference = strings.TrimSpace(c.ImageReference)
	c.Note = strings.TrimSpace(c.Note)
	return c.Validate()
}

func (c CreateWorkspace) Validate() error {
	if (c.ModelBindingID != nil && (*c.ModelBindingID == uuid.Nil || !c.AuthorizeModelCredential)) || (c.ModelBindingID == nil && c.AuthorizeModelCredential) {
		return ErrInvalidCommand
	}
	if c.TeamID == uuid.Nil || c.ProjectID == uuid.Nil || (c.OwnerUserID != nil && *c.OwnerUserID == uuid.Nil) || !validDefaultBranch(c.SourceBranch) ||
		!commitPattern.MatchString(c.SourceCommit) || !validDefaultBranch(c.WorkBranch) ||
		c.SourceBranch == c.WorkBranch || len(c.Note) > 500 || len(c.ImageReference) > 2048 {
		return errors.New("invalid create workspace command")
	}
	if c.EnvironmentVersionID != nil {
		if *c.EnvironmentVersionID == uuid.Nil || c.ImageReference != "" {
			return errors.New("provide a version ID or a direct image reference")
		}
		return nil
	}
	if c.ImageReference == "" {
		return nil // Resolve the project default inside the command transaction.
	}
	parts := strings.Split(c.ImageReference, "@")
	if len(parts) != 2 || !validImageReferenceName(parts[0]) || !imageDigestPattern.MatchString(parts[1]) {
		return errors.New("workspace image must use an immutable sha256 digest")
	}
	return nil
}

func validImageReferenceName(value string) bool {
	if !imageReferencePattern.MatchString(value) || strings.Contains(value, "://") || strings.Contains(value, "//") || strings.HasSuffix(value, "/") {
		return false
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

type UpdateWorkspaceNote struct {
	TeamID          uuid.UUID `json:"team_id"`
	ProjectID       uuid.UUID `json:"project_id"`
	WorkspaceID     uuid.UUID `json:"workspace_id"`
	ExpectedVersion int       `json:"expected_version"`
	Note            string    `json:"note"`
}

func (c *UpdateWorkspaceNote) Normalize() error {
	c.Note = strings.TrimSpace(c.Note)
	return c.Validate()
}

func (c UpdateWorkspaceNote) Validate() error {
	if c.TeamID == uuid.Nil || c.ProjectID == uuid.Nil || c.WorkspaceID == uuid.Nil || c.ExpectedVersion <= 0 || len(c.Note) > 500 {
		return errors.New("invalid update workspace note command")
	}
	return nil
}

func (c *CreateProject) Normalize() error {
	c.Slug = strings.ToLower(strings.TrimSpace(c.Slug))
	c.Name = strings.TrimSpace(c.Name)
	c.Description = strings.TrimSpace(c.Description)
	c.DefaultBranch = strings.TrimSpace(c.DefaultBranch)
	if c.Name == "" {
		c.Name = c.Slug
	}
	c.RepositoryURL = strings.TrimSpace(c.RepositoryURL)
	if c.RepositoryURL == "" {
		return c.Validate()
	}
	if c.DefaultBranch == "" {
		c.DefaultBranch = "main"
	}
	repositoryURL, err := normalizeRepositoryURL(c.RepositoryURL)
	if err != nil {
		return err
	}
	c.RepositoryURL = repositoryURL
	return c.Validate()
}

func (c CreateProject) Validate() error {
	if c.TeamID == uuid.Nil || (c.Slug != "" && !slugPattern.MatchString(c.Slug)) || c.Name == "" || len(c.Name) > 200 ||
		len(c.Description) > 500 || len(c.RepositoryURL) > 2048 ||
		(c.RepositoryURL == "" && c.DefaultBranch != "") || (c.RepositoryURL != "" && !validDefaultBranch(c.DefaultBranch)) {
		return errors.New("invalid create project command")
	}
	return nil
}

func normalizeRepositoryURL(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	parsed, err := url.Parse(value)
	if err != nil || strings.ToLower(parsed.Scheme) != "https" || parsed.Host == "" || parsed.User != nil ||
		parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Opaque != "" {
		return "", errors.New("invalid repository URL")
	}
	path := strings.TrimSuffix(parsed.Path, "/")
	segments := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(segments) < 2 {
		return "", errors.New("repository URL must identify a repository")
	}
	for _, segment := range segments {
		if segment == "" || segment == "." || segment == ".." || !repositoryPathSegmentPattern.MatchString(segment) {
			return "", errors.New("invalid repository URL path")
		}
	}
	parsed.Scheme = "https"
	parsed.Host = strings.ToLower(parsed.Host)
	parsed.Path = path
	parsed.RawPath = ""
	return parsed.String(), nil
}

func validDefaultBranch(value string) bool {
	if !branchPattern.MatchString(value) || strings.Contains(value, "..") || strings.Contains(value, "//") || strings.Contains(value, "@{") || strings.HasSuffix(value, ".") || strings.HasSuffix(value, "/") {
		return false
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == "" || segment == "." || strings.HasSuffix(segment, ".lock") {
			return false
		}
	}
	return true
}

type GrantMembership struct {
	MembershipID    *uuid.UUID `json:"membership_id,omitempty"`
	ExpectedVersion int        `json:"expected_version,omitempty"`
	TeamID          uuid.UUID  `json:"team_id"`
	UserID          uuid.UUID  `json:"user_id"`
	Role            team.Role  `json:"role"`
	EffectiveAt     time.Time  `json:"effective_at"`
	ExpiresAt       *time.Time `json:"expires_at,omitempty"`
}

func (c *GrantMembership) Normalize() error {
	if !c.EffectiveAt.IsZero() {
		c.EffectiveAt = c.EffectiveAt.UTC()
	}
	if c.ExpiresAt != nil {
		value := c.ExpiresAt.UTC()
		c.ExpiresAt = &value
	}
	return c.Validate()
}
func (c GrantMembership) Validate() error {
	if c.MembershipID == nil && c.ExpectedVersion != 0 || c.MembershipID != nil && (*c.MembershipID == uuid.Nil || c.ExpectedVersion <= 0 || !c.EffectiveAt.IsZero() || c.ExpiresAt != nil) {
		return errors.New("invalid membership change")
	}
	if c.TeamID == uuid.Nil || c.UserID == uuid.Nil || !c.Role.Valid() || (!c.EffectiveAt.IsZero() && c.EffectiveAt.Location() != time.UTC) || (c.ExpiresAt != nil && c.ExpiresAt.Location() != time.UTC) || (c.ExpiresAt != nil && !c.EffectiveAt.IsZero() && !c.ExpiresAt.After(c.EffectiveAt)) {
		return errors.New("invalid grant membership command")
	}
	return nil
}

type RevokeMembership struct {
	TeamID          uuid.UUID `json:"team_id"`
	MembershipID    uuid.UUID `json:"membership_id"`
	ExpectedVersion int       `json:"expected_version"`
}

func (c RevokeMembership) Validate() error {
	if c.TeamID == uuid.Nil || c.MembershipID == uuid.Nil || c.ExpectedVersion <= 0 {
		return errors.New("invalid revoke membership command")
	}
	return nil
}

type canonicalCommand struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

func CanonicalPayload(value any) ([]byte, error) {
	var commandType string
	switch typed := value.(type) {
	case systemArgoAudit:
		value, commandType = typed, "system.argo.configure"
	case ConfigureProjectCI:
		value, commandType = typed, "project.ci.configure"
	case SaveBuildPlan:
		value, commandType = typed, "project.ci.plan.save"
	case RunProjectCI:
		value, commandType = typed, "project.ci.run"
	case projectci.BuildBatch:
		value, commandType = typed, "project.ci.batch"
	case VerifyArtifact:
		value, commandType = typed, "artifact.verify"
	case VerifyDeployment:
		value, commandType = typed, "deployment.verify"
	case delivery.ApprovalAction:
		value, commandType = typed, "promotion.approval"
	case SaveApplication:
		value, commandType = typed, "application.save"
	case CreateRelease:
		value, commandType = typed, "release.create"
	case ConfigureBinding:
		value, commandType = typed, "binding.configure"
	case RequestDeployment:
		value, commandType = typed, "deployment.request"
	case CancelProjectCI:
		value, commandType = typed, "project.ci.cancel"
	case CreateUser:
		if typed.Email == "" || typed.DisplayName == "" {
			return nil, ErrInvalidCommand
		}
		value, commandType = typed, "user.create"
	case CreateModelProvider:
		if err := typed.Validate(); err != nil {
			return nil, err
		}
		commandType = "model_provider.create"
	case CreateModelBinding:
		if err := typed.Validate(); err != nil {
			return nil, err
		}
		commandType = "model_binding.create"
	case CheckModelBinding:
		if err := typed.Validate(); err != nil {
			return nil, err
		}
		commandType = "model_binding.check"
	case UpdateProjectRepositoryCredential:
		if err := typed.Validate(); err != nil {
			return nil, err
		}
		value, commandType = typed, "project.repository_credential.update"
	case credentialRegistrationAudit:
		if typed.TeamID == uuid.Nil || typed.SecretCommitment == "" {
			return nil, ErrInvalidCommand
		}
		value, commandType = typed, "credential.register"
	case GenerateDeploymentKey:
		typed.Name = strings.TrimSpace(typed.Name)
		if typed.Name == "" || len(typed.Name) > 100 || strings.IndexFunc(typed.Name, unicode.IsControl) >= 0 {
			return nil, ErrInvalidCommand
		}
		value, commandType = typed, "deployment_key.create"
	case RevokeDeploymentKey:
		if typed.KeyID == uuid.Nil {
			return nil, ErrInvalidCommand
		}
		value, commandType = typed, "deployment_key.revoke"
	case RevokeCredential:
		if typed.TeamID == uuid.Nil || typed.CredentialID == uuid.Nil {
			return nil, ErrInvalidCommand
		}
		value, commandType = typed, "credential.revoke"
	case BuildEnvironmentVersion:
		if err := typed.Normalize(); err != nil {
			return nil, err
		}
		value, commandType = typed, "development_environment.version.build"
	case CheckEnvironmentVersion:
		if err := typed.Validate(); err != nil {
			return nil, err
		}
		value, commandType = typed, "development_environment.version.check"
	case RegisterSSHKey:
		if err := typed.Normalize(); err != nil {
			return nil, err
		}
		value, commandType = typed, "ssh_key.register"
	case RevokeSSHKey:
		if typed.KeyID == uuid.Nil {
			return nil, ErrInvalidCommand
		}
		value, commandType = typed, "ssh_key.revoke"
	case CreateDevelopmentEnvironment:
		if err := typed.Normalize(); err != nil {
			return nil, err
		}
		value, commandType = typed, "development_environment.create"
	case CreateDevelopmentEnvironmentVersion:
		if err := typed.Normalize(); err != nil {
			return nil, err
		}
		value, commandType = typed, "development_environment.version.create"
	case CreateTeam:
		if err := typed.Normalize(); err != nil {
			return nil, err
		}
		// Preserve pre-note command hashes and keep free text out of receipts.
		if typed.Note != "" {
			typed.Note = fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(typed.Note)))
		}
		value, commandType = typed, "team.create"
	case CreateProject:
		if err := typed.Normalize(); err != nil {
			return nil, err
		}
		value, commandType = typed, "project.create"
	case UpdateProjectDefaultEnvironment:
		if err := typed.Validate(); err != nil {
			return nil, err
		}
		value, commandType = typed, "project.default_environment.update"
	case CreateWorkspace:
		if err := typed.Normalize(); err != nil {
			return nil, err
		}
		value, commandType = typed, "workspace.create"
	case RetryWorkspace:
		if err := typed.Validate(); err != nil {
			return nil, err
		}
		value, commandType = typed, "workspace.provision.retry"
	case WorkspaceLifecycle:
		if err := typed.Validate(); err != nil {
			return nil, err
		}
		value, commandType = typed, "workspace."+string(typed.Action)
	case UpdateWorkspaceNote:
		if err := typed.Normalize(); err != nil {
			return nil, err
		}
		value, commandType = typed, "workspace.note.update"
	case GrantMembership:
		if err := typed.Normalize(); err != nil {
			return nil, err
		}
		value, commandType = typed, "membership.grant"
	case RevokeMembership:
		if err := typed.Validate(); err != nil {
			return nil, err
		}
		value, commandType = typed, "membership.revoke"
	default:
		return nil, errors.New("unsupported command type")
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return json.Marshal(canonicalCommand{Type: commandType, Payload: payload})
}

func Canonicalize(value any) ([]byte, error) {
	return CanonicalPayload(value)
}

func Hash(value any) ([32]byte, error) {
	payload, err := CanonicalPayload(value)
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(payload), nil
}

func CanonicalHash(value any) ([32]byte, error) {
	return Hash(value)
}
