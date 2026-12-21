package devenvironment

import (
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

type Scope string

const (
	ScopePlatform Scope = "platform"
	ScopeUser     Scope = "user"
)

var (
	slugPattern    = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	versionPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9._-]{0,62}[a-z0-9])?$`)
	imagePattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]*@sha256:[0-9a-f]{64}$`)
	userPattern    = regexp.MustCompile(`^(?:[a-z_][a-z0-9_-]{0,31}|[0-9]{1,10})(?::(?:[a-z_][a-z0-9_-]{0,31}|[0-9]{1,10}))?$`)
)

type Environment struct {
	ID          uuid.UUID
	TeamID      *uuid.UUID
	OwnerUserID *uuid.UUID
	Scope       Scope
	Slug        string
	Name        string
	Description string
	CreatedAt   time.Time
}

func (e Environment) VisibleTo(teamID uuid.UUID) bool {
	return e.Scope == ScopePlatform || (e.Scope == ScopeUser && e.TeamID != nil && *e.TeamID == teamID)
}

func (e Environment) Validate() error {
	if e.ID == uuid.Nil || !slugPattern.MatchString(e.Slug) || strings.TrimSpace(e.Name) == "" || e.Name != strings.TrimSpace(e.Name) ||
		len(e.Name) > 200 || len(e.Description) > 500 || e.Description != strings.TrimSpace(e.Description) ||
		e.CreatedAt.IsZero() || e.CreatedAt.Location() != time.UTC {
		return errors.New("invalid development environment")
	}
	if e.Scope == ScopePlatform && e.TeamID == nil && e.OwnerUserID == nil {
		return nil
	}
	if e.Scope == ScopeUser && e.TeamID != nil && *e.TeamID != uuid.Nil && e.OwnerUserID != nil && *e.OwnerUserID != uuid.Nil {
		return nil
	}
	return errors.New("invalid development environment scope")
}

// Configuration is immutable once a version is registered. Registration does not
// assert that the image exists or that its IDE and SSH endpoints are healthy.
type Configuration struct {
	RegistryCredentialID *uuid.UUID `json:"registry_credential_id,omitempty"`
	ImageReference       string     `json:"image_reference"`
	IDEPort              int        `json:"ide_port"`
	IDEPath              string     `json:"ide_path"`
	HealthcheckPath      string     `json:"healthcheck_path"`
	SSHPort              int        `json:"ssh_port"`
	SSHUser              string     `json:"ssh_user"`
	RunUser              string     `json:"run_user"`
	StartupCommand       []string   `json:"startup_command"`
	AITools              []string   `json:"ai_tools"`
}

func (c *Configuration) Normalize() error {
	c.ImageReference = strings.TrimSpace(c.ImageReference)
	c.IDEPath, c.HealthcheckPath, c.RunUser = strings.TrimSpace(c.IDEPath), strings.TrimSpace(c.HealthcheckPath), strings.TrimSpace(c.RunUser)
	if c.IDEPort == 0 {
		c.IDEPort = 8080
	}
	if c.SSHPort == 0 {
		c.SSHPort = 22
	}
	if c.IDEPath == "" {
		c.IDEPath = "/"
	}
	if c.HealthcheckPath == "" {
		c.HealthcheckPath = "/healthz"
	}
	if c.RunUser == "" {
		c.RunUser = "1000:1000"
	}
	c.AITools = append([]string{}, c.AITools...)
	slices.Sort(c.AITools)
	c.AITools = slices.Compact(c.AITools)
	c.StartupCommand = append([]string{}, c.StartupCommand...)
	return c.Validate()
}

func (c Configuration) Validate() error {
	if c.RegistryCredentialID != nil && *c.RegistryCredentialID == uuid.Nil {
		return errors.New("invalid registry credential reference")
	}
	if c.SSHUser != "" && !regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`).MatchString(c.SSHUser) {
		return errors.New("invalid SSH user")
	}
	if !ValidImageReference(c.ImageReference) || c.IDEPort < 1 || c.IDEPort > 65535 || c.SSHPort < 1 || c.SSHPort > 65535 ||
		c.IDEPort == c.SSHPort || !validPath(c.IDEPath) || !validPath(c.HealthcheckPath) || !userPattern.MatchString(c.RunUser) ||
		len(c.StartupCommand) > 32 || len(c.AITools) > 2 {
		return errors.New("invalid development environment configuration")
	}
	for i, arg := range c.StartupCommand {
		if len(arg) > 2048 || strings.ContainsRune(arg, 0) || (i == 0 && strings.TrimSpace(arg) == "") {
			return errors.New("invalid startup command")
		}
	}
	for i, tool := range c.AITools {
		if (tool != "claude_code" && tool != "codex") || (i > 0 && c.AITools[i-1] >= tool) {
			return errors.New("invalid AI tools")
		}
	}
	return nil
}

func ValidImageReference(value string) bool {
	if len(value) > 2048 || !imagePattern.MatchString(value) || strings.Contains(value, "://") || strings.Contains(value, "//") {
		return false
	}
	name := strings.Split(value, "@")[0]
	if strings.HasSuffix(name, "/") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}

func validPath(value string) bool {
	u, err := url.ParseRequestURI(value)
	if err != nil || len(value) > 1024 || !strings.HasPrefix(value, "/") || u.Host != "" || u.IsAbs() || u.ForceQuery || u.RawQuery != "" ||
		u.Fragment != "" || strings.Contains(u.Path, "//") || strings.Contains(u.Path, "\\") || strings.ContainsRune(u.Path, 0) {
		return false
	}
	for _, part := range strings.Split(u.Path, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}

func ValidVersionName(value string) bool {
	return versionPattern.MatchString(value) && !strings.Contains(value, "..")
}

type Version struct {
	ID            uuid.UUID
	EnvironmentID uuid.UUID
	Name          string
	Configuration
	CreatedByUserID uuid.UUID
	CreatedAt       time.Time
}

func (v Version) Validate() error {
	if v.ID == uuid.Nil || v.EnvironmentID == uuid.Nil || v.CreatedByUserID == uuid.Nil || !ValidVersionName(v.Name) ||
		v.CreatedAt.IsZero() || v.CreatedAt.Location() != time.UTC {
		return errors.New("invalid development environment version")
	}
	return v.Configuration.Validate()
}
