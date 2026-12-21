package workspaceaccess

import (
	"errors"
	"net"
	"net/url"
	"os"
	"regexp"
	"rock/internal/controlplane/sshkey"
	"rock/internal/controlplane/workspaceruntime"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

// Each Workspace must have a separate origin, outside the control-plane origin.
type Config struct {
	SSHAddress        string
	SSHHostPublicKey  string
	URLTemplate       string
	ControlOrigin     string
	Namespace         string
	KubernetesRuntime *workspaceruntime.KubernetesOptions
}

func LoadConfig() (Config, error) {
	c := Config{URLTemplate: os.Getenv("ROCK_WORKSPACE_URL_TEMPLATE"), ControlOrigin: os.Getenv("ROCK_CONTROL_PLANE_PUBLIC_ORIGIN"), Namespace: os.Getenv("ROCK_WORKSPACE_NAMESPACE")}
	if path := os.Getenv("ROCK_WORKSPACE_KUBERNETES_CONFIG_FILE"); path != "" {
		options, err := workspaceruntime.LoadKubernetesOptions(path)
		if err != nil {
			return c, err
		}
		c.KubernetesRuntime = &options
	}
	c.SSHAddress = os.Getenv("ROCK_WORKSPACE_SSH_PUBLIC_ADDRESS")
	if file := os.Getenv("ROCK_WORKSPACE_SSH_HOST_PUBLIC_KEY_FILE"); file != "" {
		data, err := os.ReadFile(file)
		if err != nil {
			return c, errors.New("read SSH gateway public host key")
		}
		c.SSHHostPublicKey = strings.TrimSpace(string(data))
	}
	if c.SSHAddress != "" || c.SSHHostPublicKey != "" {
		host, port, err := net.SplitHostPort(c.SSHAddress)
		number, _ := strconv.Atoi(port)
		_, _, keyErr := sshkey.Normalize(c.SSHHostPublicKey)
		if err != nil || host == "" || strings.HasPrefix(host, "-") || !regexp.MustCompile(`^[a-zA-Z0-9.:-]+$`).MatchString(host) || number < 1 || number > 65535 || keyErr != nil {
			return c, errors.New("invalid SSH gateway public configuration")
		}
	}
	if c.URLTemplate == "" && c.Namespace == "" && c.SSHAddress == "" && c.SSHHostPublicKey == "" {
		return c, nil
	}
	return c, c.Validate()
}

func (c Config) SSHEnabled() bool {
	return c.Enabled() && c.SSHAddress != "" && c.SSHHostPublicKey != ""
}

func (c Config) Enabled() bool { return c.URLTemplate != "" }

func (c Config) Validate() error {
	u, err := url.Parse(strings.Replace(c.URLTemplate, "{workspace_id}", "workspace-placeholder", 1))
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") ||
		!strings.HasPrefix(u.Hostname(), "workspace-placeholder.") || strings.Count(c.URLTemplate, "{workspace_id}") != 1 || c.Namespace == "" {
		return errors.New("Workspace URL must use an exclusive {workspace_id} subdomain")
	}
	control, err := url.Parse(c.ControlOrigin)
	if err != nil || control.User != nil || control.Host == "" || control.Path != "" || control.RawQuery != "" || control.Fragment != "" {
		return errors.New("invalid control-plane public origin")
	}
	if !validScheme(u) || !validScheme(control) {
		return errors.New("Workspace origins require HTTPS, except local development")
	}
	suffix := strings.TrimPrefix(u.Hostname(), "workspace-placeholder.")
	if suffix == "" || strings.ContainsAny(suffix, "{}*") || control.Hostname() == suffix || strings.HasSuffix(control.Hostname(), "."+suffix) {
		return errors.New("Workspace domain must be isolated from the control-plane domain")
	}
	return nil
}

func validScheme(u *url.URL) bool {
	h := u.Hostname()
	return u.Scheme == "https" || (u.Scheme == "http" && (h == "localhost" || h == "127.0.0.1" || strings.HasSuffix(h, ".localhost")))
}

func (c Config) Origin(id uuid.UUID) string {
	return strings.TrimSuffix(strings.Replace(c.URLTemplate, "{workspace_id}", id.String(), 1), "/")
}
func (c Config) FormSource() string {
	return strings.TrimSuffix(strings.Replace(c.URLTemplate, "{workspace_id}", "*", 1), "/")
}

func (c Config) WorkspaceHost(host string) (uuid.UUID, bool) {
	label, _, found := strings.Cut(host, ".")
	id, err := uuid.Parse(label)
	if !found || err != nil || id == uuid.Nil || label != id.String() {
		return uuid.Nil, false
	}
	u, _ := url.Parse(c.Origin(id))
	return id, u != nil && host == u.Host
}
