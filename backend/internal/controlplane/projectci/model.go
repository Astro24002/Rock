package projectci

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/project"
)

var (
	ErrNotFound        = errors.New("project CI not found")
	ErrInvalid         = errors.New("invalid CI configuration")
	ErrConflict        = errors.New("CI configuration changed")
	ErrNotConfigured   = errors.New("project CI is not configured")
	ErrCredential      = errors.New("Argo credential unavailable")
	ErrNoWork          = errors.New("no CI work")
	ErrLeaseLost       = errors.New("CI lease lost")
	ErrRemote          = errors.New("Argo unavailable")
	ErrRemoteDenied    = errors.New("Argo access denied")
	ErrRemoteMissing   = errors.New("Argo resource not found")
	ErrTemplateInvalid = errors.New("invalid Argo workflow template")
)

type TemplateError struct{ Message string }

func (e *TemplateError) Error() string { return e.Message }
func (e *TemplateError) Unwrap() error { return ErrTemplateInvalid }

func TemplateErrorMessage(err error) string {
	var detail *TemplateError
	if errors.As(err, &detail) {
		return detail.Message
	}
	return "Argo 拒绝创建工作流，请检查执行入口、参数和模板配置。"
}

type Config struct {
	Dockerfile        *DockerfileBuild  `json:"dockerfile,omitempty"`
	DefinitionVersion int               `json:"definition_version,omitempty"`
	Parameters        map[string]string `json:"parameters,omitempty"`
	Manifest          string            `json:"-"`
	SecretMode        string            `json:"secret_mode,omitempty"`
	RegistryKey       string            `json:"registry_key,omitempty"`
	RegistryVersion   int               `json:"registry_version,omitempty"`
	Environment       map[string]string `json:"environment_parameters,omitempty"`
	PlatformVersion   int               `json:"platform_version,omitempty"`
	ProjectID         uuid.UUID         `json:"project_id"`
	TeamID            uuid.UUID         `json:"team_id"`
	Version           int               `json:"version"`
	ServerURL         string            `json:"server_url"`
	Namespace         string            `json:"namespace"`
	Template          string            `json:"workflow_template"`
	CredentialID      uuid.UUID         `json:"credential_id"`
	Enabled           bool              `json:"enabled"`
	UpdatedAt         time.Time         `json:"updated_at"`
}

type TeamWorkflow struct {
	ProjectID   string `json:"project_id"`
	ProjectName string `json:"project_name"`
	Template    string `json:"workflow_template"`
	Enabled     bool   `json:"enabled"`
}

var environmentValue = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_./:-]{0,252}$`)

func ValidEnvironment(values map[string]string) bool {
	for name, value := range values {
		switch name {
		case "build-script-relative-path":
			if !validScriptPath(value) {
				return false
			}
		case GitSecretParam, RegistrySecretParam:
			if value != "" && (len(value) > 253 || !configMapName.MatchString(value)) {
				return false
			}
		case "extra-env-configmap-name", "registry-namespace":
			if value != "" && !environmentValue.MatchString(value) {
				return false
			}
		case "registry", "image-version":
			if !environmentValue.MatchString(value) {
				return false
			}
		case "image-version-add-git-hash":
			if value != "true" && value != "false" {
				return false
			}
		case "git-revision":
			if value != "<commit-sha>" {
				return false
			}
		default:
			return false
		}
	}
	return true
}

var resourceName = regexp.MustCompile(`^[a-z0-9](?:[-a-z0-9]*[a-z0-9])?$`)
var commitHash = regexp.MustCompile(`^[a-f0-9]{40}$`)

func (c *Config) Normalize() error {
	c.ServerURL, c.Namespace, c.Template = strings.TrimSpace(c.ServerURL), strings.TrimSpace(c.Namespace), strings.TrimSpace(c.Template)
	name, username := "argo", ""
	if c.ProjectID == uuid.Nil || c.TeamID == uuid.Nil || (c.CredentialID == uuid.Nil && c.PlatformVersion < 1) || c.Version < 1 || len(c.Namespace) > 63 || len(c.Template) > 63 || !resourceName.MatchString(c.Namespace) || !resourceName.MatchString(c.Template) || credential.Normalize(&name, credential.ArgoToken, &c.ServerURL, &username) != nil {
		return ErrInvalid
	}
	return nil
}

type ServerConfig struct {
	Version   int       `json:"version"`
	ServerURL string    `json:"server_url"`
	Namespace string    `json:"namespace"`
	Enabled   bool      `json:"enabled"`
	HasToken  bool      `json:"has_token"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (c *ServerConfig) Normalize() error {
	c.Namespace = strings.TrimSpace(c.Namespace)
	name, username := "argo", ""
	if c.Version < 1 || len(c.Namespace) > 63 || !resourceName.MatchString(c.Namespace) || credential.Normalize(&name, credential.ArgoToken, &c.ServerURL, &username) != nil {
		return ErrInvalid
	}
	return nil
}

func ValidTemplate(value string) bool { return len(value) <= 63 && resourceName.MatchString(value) }

func ValidCommit(value string) bool { return commitHash.MatchString(value) }

type Step struct {
	InputContextDigest  string     `json:"input_context_digest,omitempty"`
	OutputContextDigest string     `json:"output_context_digest,omitempty"`
	ID                  string     `json:"id"`
	Name                string     `json:"name"`
	Type                string     `json:"type"`
	Status              string     `json:"status"`
	StartedAt           *time.Time `json:"started_at,omitempty"`
	FinishedAt          *time.Time `json:"finished_at,omitempty"`
}

type Result struct {
	Deployment        *project.ActivityEntry `json:"deployment,omitempty"`
	ErrorMessage      string                 `json:"error_message,omitempty"`
	Status            string                 `json:"status"`
	ErrorCode         string                 `json:"error_code,omitempty"`
	Steps             []Step                 `json:"steps"`
	WorkflowUID       string                 `json:"workflow_uid,omitempty"`
	ContextPending    bool                   `json:"context_pending,omitempty"`
	TemplateVersion   string                 `json:"template_version,omitempty"`
	StartedAt         *time.Time             `json:"started_at,omitempty"`
	FinishedAt        *time.Time             `json:"finished_at,omitempty"`
	ArtifactStatus    string                 `json:"artifact_status,omitempty"`
	ArtifactErrorCode string                 `json:"artifact_error_code,omitempty"`
	ArtifactReference string                 `json:"artifact_reference,omitempty"`
	ArtifactDigest    string                 `json:"artifact_digest,omitempty"`
}

type Run struct {
	ID              uuid.UUID `json:"id"`
	ProjectID       uuid.UUID `json:"project_id"`
	TeamID          uuid.UUID `json:"team_id"`
	RequestedBy     uuid.UUID `json:"requested_by"`
	RepositoryURL   string    `json:"repository_url"`
	Branch          string    `json:"branch"`
	Commit          string    `json:"commit"`
	Configuration   Config    `json:"configuration"`
	WorkflowName    string    `json:"workflow_name"`
	CancelRequested bool      `json:"cancel_requested"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
	Result
}

func (r Run) Terminal() bool {
	return r.Status == "succeeded" || r.Status == "failed" || r.Status == "canceled"
}
func (r Run) WorkflowURL() string {
	return r.Configuration.ServerURL + "/workflows/" + url.PathEscape(r.Configuration.Namespace) + "/" + url.PathEscape(r.WorkflowName)
}
func WorkflowName(id uuid.UUID) string { return "rock-ci-" + strings.ReplaceAll(id.String(), "-", "") }

type Claim struct{ MessageID, RunID, Token uuid.UUID }
type Input struct {
	LogOptions  LogOptions                 `json:"-"`
	CanDispatch func(context.Context) bool `json:"-"`
	Run         Run
	Token       []byte
}
