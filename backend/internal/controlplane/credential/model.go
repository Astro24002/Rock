package credential

import (
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
)

var ErrUnavailable = errors.New("credential encryption is not configured")
var ErrNotFound = errors.New("credential not found")
var ErrNameExists = errors.New("credential name already exists")
var ErrDenied = errors.New("credential access denied")

type Kind string

const (
	GitHTTPS    Kind = "git_https"
	Registry    Kind = "registry"
	ModelAPIKey Kind = "model_api_key"
	ArgoToken   Kind = "argo_token"
)

type Metadata struct {
	ID          uuid.UUID  `json:"id"`
	TeamID      uuid.UUID  `json:"team_id"`
	OwnerUserID uuid.UUID  `json:"owner_user_id"`
	Ownership   string     `json:"ownership,omitempty"`
	Name        string     `json:"name"`
	Kind        Kind       `json:"kind"`
	Endpoint    string     `json:"endpoint"`
	Username    string     `json:"username"`
	Status      string     `json:"status"`
	CreatedAt   time.Time  `json:"created_at"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
}

func Normalize(name *string, kind Kind, endpoint, username *string) error {
	*name = strings.ToLower(strings.TrimSpace(*name))
	*username = strings.TrimSpace(*username)
	*endpoint = strings.TrimSpace(*endpoint)
	if !regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`).MatchString(*name) || len(*username) > 200 || strings.ContainsAny(*username, ":\r\n\x00") {
		return errors.New("invalid credential metadata")
	}
	if (kind == GitHTTPS || kind == Registry) && *username == "" {
		return errors.New("credential username required")
	}
	if kind != GitHTTPS && kind != Registry && kind != ModelAPIKey && kind != ArgoToken {
		return errors.New("invalid credential kind")
	}
	if (kind == ModelAPIKey || kind == ArgoToken) && *username != "" {
		return errors.New("model credential does not use a username")
	}
	u, err := url.Parse(*endpoint)
	if err != nil || len(*endpoint) > 2048 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(*endpoint, "\\\r\n\x00") {
		return errors.New("invalid credential endpoint")
	}
	if u.Port() != "" {
		port, err := strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return errors.New("invalid endpoint port")
		}
	}
	if kind != ModelAPIKey && kind != ArgoToken && u.Path != "" && u.Path != "/" {
		return errors.New("credential endpoint must be an origin")
	}
	if strings.Contains(u.Path, "//") {
		return errors.New("invalid credential endpoint")
	}
	for _, part := range strings.Split(u.Path, "/") {
		if part == "." || part == ".." {
			return errors.New("invalid credential endpoint")
		}
	}
	u.Host = strings.ToLower(u.Host)
	if strings.HasSuffix(u.Host, ":443") {
		u.Host = strings.TrimSuffix(u.Host, ":443")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	*endpoint = u.String()
	return nil
}

func ValidSecret(value string) bool {
	return len(value) > 0 && len(value) <= 16384 && !strings.ContainsFunc(value, unicode.IsControl) && strings.TrimSpace(value) == value
}

func (m Metadata) Validate() error {
	name, endpoint, username := m.Name, m.Endpoint, m.Username
	if m.ID == uuid.Nil || m.TeamID == uuid.Nil || m.OwnerUserID == uuid.Nil || m.CreatedAt.IsZero() || m.CreatedAt.Location() != time.UTC {
		return errors.New("invalid credential identity")
	}
	if m.Ownership != "" && m.Ownership != "personal" && !(m.Ownership == "team" && (m.Kind == GitHTTPS || m.Kind == Registry || m.Kind == ModelAPIKey || m.Kind == ArgoToken)) {
		return errors.New("invalid credential ownership")
	}
	if Normalize(&name, m.Kind, &endpoint, &username) != nil || name != m.Name || endpoint != m.Endpoint || username != m.Username {
		return errors.New("invalid credential metadata")
	}
	if (m.Status == "active" && m.RevokedAt == nil) || (m.Status == "revoked" && m.RevokedAt != nil && !m.RevokedAt.Before(m.CreatedAt)) {
		return nil
	}
	return errors.New("invalid credential status")
}
