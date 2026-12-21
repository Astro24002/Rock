package workspaceaccess

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/workspace"
	"rock/internal/controlplane/workspaceruntime"
)

var (
	ErrDenied            = errors.New("Workspace connection access denied")
	ErrNotReady          = errors.New("Workspace connection is not ready")
	ErrInvalidCredential = errors.New("invalid or expired Workspace credential")
	instancePattern      = regexp.MustCompile(`^[a-f0-9]{64}$`)
	containerPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
)

type Grant struct {
	Hash                                   string
	UserID, TeamID, ProjectID, WorkspaceID uuid.UUID
	InstanceID                             string
	AccessGeneration                       string
	ExpiresAt                              time.Time
	SessionExpiresAt                       time.Time
}

type Store interface {
	FindWorkspace(context.Context, uuid.UUID) (workspace.Workspace, error)
	FindUser(context.Context, uuid.UUID) (identity.User, error)
	FindEffectiveMembership(context.Context, uuid.UUID, uuid.UUID, time.Time) (team.MembershipContext, error)
	FindDevelopmentEnvironmentVersion(context.Context, uuid.UUID) (devenvironment.Version, error)
	SaveWorkspaceTicket(context.Context, Grant, time.Time) error
	ExchangeWorkspaceTicket(context.Context, string, uuid.UUID, string, time.Time) (Grant, error)
	FindWorkspaceSession(context.Context, string, uuid.UUID, time.Time) (Grant, error)
	DeleteWorkspaceSession(context.Context, string) error
}

type Service struct {
	Store              Store
	Config             Config
	KubernetesResolver interface {
		ResolveAddress(context.Context, workspace.Workspace, devenvironment.Configuration) (string, error)
	}
	KubernetesSSHResolver interface {
		ResolveSSHAddress(context.Context, workspace.Workspace, devenvironment.Configuration) (string, error)
	}
}
type Ticket struct {
	URL       string    `json:"url"`
	Ticket    string    `json:"ticket"`
	ExpiresAt time.Time `json:"expires_at"`
}

func Token() (string, error) {
	var data [32]byte
	if _, err := rand.Read(data[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(data[:]), nil
}

func Hash(token string) string {
	decoded, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(decoded) != 32 {
		return ""
	}
	hash := sha256.Sum256([]byte(token))
	return hex.EncodeToString(hash[:])
}

func (s *Service) Available(w workspace.Workspace, user uuid.UUID, role team.Role) bool {
	return s.connectionEligible(w, user, role) && w.Runtime.IDEReady
}

func (s *Service) connectionEligible(w workspace.Workspace, user uuid.UUID, role team.Role) bool {
	if !s.Config.Enabled() || w.Status != workspace.StatusReady || !w.Runtime.HealthFresh(time.Now().UTC()) ||
		w.Runtime.InstanceID == "" || !role.CanDevelop() || (w.OwnerUserID != user && !role.Has(team.RoleAdmin)) {
		return false
	}
	switch w.Runtime.Backend {
	case "", "docker":
		return w.Runtime.GatewayNamespace == s.Config.Namespace
	case "kubernetes":
		return s.Config.KubernetesRuntime != nil && w.Runtime.Namespace == s.Config.KubernetesRuntime.Namespace &&
			w.Runtime.GatewayNamespace == w.Runtime.Namespace && w.Runtime.VolumeUID != "" && w.Runtime.NetworkPolicyUID != ""
	default:
		return false
	}
}

func (s *Service) authorize(ctx context.Context, user, teamID, projectID, workspaceID uuid.UUID, now time.Time) (workspace.Workspace, error) {
	w, err := s.authorizeWorkspace(ctx, user, teamID, projectID, workspaceID, now)
	if err == nil && !w.Runtime.IDEReady {
		return w, ErrNotReady
	}
	return w, err
}

func (s *Service) authorizeWorkspace(ctx context.Context, user, teamID, projectID, workspaceID uuid.UUID, now time.Time) (workspace.Workspace, error) {
	w, err := s.Store.FindWorkspace(ctx, workspaceID)
	if err != nil {
		return w, err
	}
	if w.TeamID != teamID || w.ProjectID != projectID {
		return w, ErrDenied
	}
	u, err := s.Store.FindUser(ctx, user)
	if err != nil {
		return w, err
	}
	if !u.IsActive() {
		return w, ErrDenied
	}
	m, err := s.Store.FindEffectiveMembership(ctx, user, teamID, now)
	if errors.Is(err, team.ErrAccessDenied) {
		return w, ErrDenied
	}
	if err != nil {
		return w, err
	}
	if w.OwnerUserID != user && !m.Membership.Role.Has(team.RoleAdmin) {
		return w, ErrDenied
	}
	if !m.Membership.Role.CanDevelop() {
		return w, ErrDenied
	}
	if !s.connectionEligible(w, user, m.Membership.Role) {
		return w, ErrNotReady
	}
	if w.Runtime.Backend == "kubernetes" {
		id, err := uuid.Parse(w.Runtime.InstanceID)
		if err != nil || id == uuid.Nil || id.String() != w.Runtime.InstanceID {
			return w, ErrNotReady
		}
	} else if !instancePattern.MatchString(w.Runtime.InstanceID) {
		return w, ErrNotReady
	}
	if !containerPattern.MatchString(w.Name) {
		return w, ErrNotReady
	}
	return w, nil
}

func (s *Service) Issue(ctx context.Context, user, teamID, projectID, workspaceID uuid.UUID, identityExpiry time.Time) (Ticket, error) {
	if !s.Config.Enabled() {
		return Ticket{}, ErrNotReady
	}
	now := time.Now().UTC()
	w, err := s.authorize(ctx, user, teamID, projectID, workspaceID, now)
	if err != nil {
		return Ticket{}, err
	}
	token, err := Token()
	if err != nil {
		return Ticket{}, err
	}
	sessionExpiry := now.Add(30 * time.Minute)
	if !identityExpiry.IsZero() && identityExpiry.Before(sessionExpiry) {
		sessionExpiry = identityExpiry
	}
	expiry := now.Add(45 * time.Second)
	if sessionExpiry.Before(expiry) {
		expiry = sessionExpiry
	}
	if !expiry.After(now) {
		return Ticket{}, ErrInvalidCredential
	}
	grant := Grant{Hash: Hash(token), UserID: user, TeamID: teamID, ProjectID: projectID, WorkspaceID: workspaceID, InstanceID: w.Runtime.InstanceID, AccessGeneration: w.Runtime.AccessGeneration, ExpiresAt: expiry, SessionExpiresAt: sessionExpiry}
	if err = s.Store.SaveWorkspaceTicket(ctx, grant, now); err != nil {
		return Ticket{}, err
	}
	return Ticket{URL: s.Config.Origin(workspaceID) + "/_rock/connect", Ticket: token, ExpiresAt: expiry}, nil
}

func (s *Service) Exchange(ctx context.Context, workspaceID uuid.UUID, ticket string) (Grant, string, error) {
	if Hash(ticket) == "" {
		return Grant{}, "", ErrInvalidCredential
	}
	token, err := Token()
	if err != nil {
		return Grant{}, "", err
	}
	now := time.Now().UTC()
	grant, err := s.Store.ExchangeWorkspaceTicket(ctx, Hash(ticket), workspaceID, Hash(token), now)
	if err != nil {
		return Grant{}, "", err
	}
	w, err := s.authorize(ctx, grant.UserID, grant.TeamID, grant.ProjectID, grant.WorkspaceID, now)
	if err == nil && (w.Runtime.InstanceID != grant.InstanceID || w.Runtime.AccessGeneration != grant.AccessGeneration) {
		err = ErrInvalidCredential
	}
	if err != nil {
		_ = s.Store.DeleteWorkspaceSession(ctx, Hash(token))
		return Grant{}, "", err
	}
	return grant, token, nil
}

func (s *Service) Resolve(ctx context.Context, workspaceID uuid.UUID, token string) (Grant, *url.URL, string, error) {
	if Hash(token) == "" {
		return Grant{}, nil, "", ErrInvalidCredential
	}
	now := time.Now().UTC()
	g, err := s.Store.FindWorkspaceSession(ctx, Hash(token), workspaceID, now)
	if err != nil {
		return g, nil, "", err
	}
	w, err := s.authorize(ctx, g.UserID, g.TeamID, g.ProjectID, workspaceID, now)
	if err != nil {
		return g, nil, "", err
	}
	if w.Runtime.InstanceID != g.InstanceID || w.Runtime.AccessGeneration != g.AccessGeneration {
		return g, nil, "", ErrInvalidCredential
	}
	cfg := devenvironment.Configuration{ImageReference: w.ImageReference}
	if w.EnvironmentVersionID != nil {
		v, err := s.Store.FindDevelopmentEnvironmentVersion(ctx, *w.EnvironmentVersionID)
		if err != nil {
			return g, nil, "", err
		}
		cfg = v.Configuration
		if cfg.ImageReference != w.ImageReference {
			return g, nil, "", ErrNotReady
		}
	}
	if err = cfg.Normalize(); err != nil {
		return g, nil, "", ErrNotReady
	}
	host := w.Name
	if w.Runtime.Backend == "kubernetes" {
		resolver := s.KubernetesResolver
		if resolver == nil {
			resolver = workspaceruntime.PlatformKubernetes{Options: *s.Config.KubernetesRuntime}
		}
		host, err = resolver.ResolveAddress(ctx, w, cfg)
		if err != nil || net.ParseIP(host) == nil {
			return g, nil, "", ErrNotReady
		}
	}
	target := &url.URL{Scheme: "http", Host: net.JoinHostPort(host, strconv.Itoa(cfg.IDEPort))}
	return g, target, cfg.IDEPath, nil
}
