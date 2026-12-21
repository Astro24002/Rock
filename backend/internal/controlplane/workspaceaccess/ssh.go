package workspaceaccess

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/sshkey"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/workspace"
	"rock/internal/controlplane/workspaceruntime"
)

type SSHStore interface {
	FindSSHKey(context.Context, string) (sshkey.Key, error)
	ListSSHKeys(context.Context, uuid.UUID) ([]sshkey.Key, error)
}
type SSHGrant struct {
	UserID, WorkspaceID                                  uuid.UUID
	Fingerprint, InstanceID, Generation, Target, SSHUser string
	DialTarget, HostKey                                  string
}
type SSHConnection struct {
	Command              string `json:"command"`
	Config               string `json:"config"`
	KnownHosts           string `json:"known_hosts"`
	GatewayFingerprint   string `json:"gateway_fingerprint"`
	WorkspaceFingerprint string `json:"workspace_fingerprint"`
}

func (s *Service) SSHAvailable(w workspace.Workspace, user uuid.UUID, role team.Role) bool {
	return (w.Runtime.Backend != "kubernetes" || w.Runtime.SSHConfigUID != "") && s.Config.SSHEnabled() && s.connectionEligible(w, user, role) && w.Runtime.SSHReady && w.Runtime.SSHHostKey != "" && len(w.Runtime.SSHKeyFingerprints) > 0
}
func (s *Service) AuthorizeSSH(ctx context.Context, workspaceID uuid.UUID, fingerprint string) (SSHGrant, error) {
	store, ok := s.Store.(SSHStore)
	if !ok || !s.Config.SSHEnabled() {
		return SSHGrant{}, ErrNotReady
	}
	key, err := store.FindSSHKey(ctx, fingerprint)
	if err != nil {
		return SSHGrant{}, ErrDenied
	}
	w, err := s.Store.FindWorkspace(ctx, workspaceID)
	if err != nil {
		return SSHGrant{}, err
	}
	w, err = s.authorizeWorkspace(ctx, key.UserID, w.TeamID, w.ProjectID, w.ID, time.Now().UTC())
	if err != nil {
		return SSHGrant{}, err
	}
	if !w.Runtime.SSHReady || w.Runtime.SSHHostKey == "" || !slices.Contains(w.Runtime.SSHKeyFingerprints, fingerprint) {
		return SSHGrant{}, ErrNotReady
	}
	cfg := devenvironment.Configuration{ImageReference: w.ImageReference}
	if w.EnvironmentVersionID != nil {
		version, err := s.Store.FindDevelopmentEnvironmentVersion(ctx, *w.EnvironmentVersionID)
		if err != nil {
			return SSHGrant{}, err
		}
		cfg = version.Configuration
	}
	if cfg.ImageReference != w.ImageReference || cfg.Normalize() != nil || cfg.SSHUser == "" {
		return SSHGrant{}, ErrNotReady
	}
	target := net.JoinHostPort(w.Name, strconv.Itoa(cfg.SSHPort))
	dialTarget := target
	if w.Runtime.Backend == "kubernetes" {
		if w.Runtime.SSHConfigUID == "" {
			return SSHGrant{}, ErrNotReady
		}
		resolver := s.KubernetesSSHResolver
		if resolver == nil {
			resolver = workspaceruntime.PlatformKubernetes{Options: *s.Config.KubernetesRuntime}
		}
		host, err := resolver.ResolveSSHAddress(ctx, w, cfg)
		if err != nil || net.ParseIP(host) == nil {
			return SSHGrant{}, ErrNotReady
		}
		dialTarget = net.JoinHostPort(host, strconv.Itoa(cfg.SSHPort))
	}
	return SSHGrant{UserID: key.UserID, WorkspaceID: w.ID, Fingerprint: fingerprint, InstanceID: w.Runtime.InstanceID, Generation: w.Runtime.AccessGeneration, Target: target, DialTarget: dialTarget, SSHUser: cfg.SSHUser, HostKey: w.Runtime.SSHHostKey}, nil
}
func (s *Service) SSHConnection(ctx context.Context, user, teamID, projectID, workspaceID uuid.UUID) (SSHConnection, error) {
	w, err := s.authorizeWorkspace(ctx, user, teamID, projectID, workspaceID, time.Now().UTC())
	if err != nil {
		return SSHConnection{}, err
	}
	store, ok := s.Store.(SSHStore)
	if !ok {
		return SSHConnection{}, ErrNotReady
	}
	keys, err := store.ListSSHKeys(ctx, user)
	if err != nil {
		return SSHConnection{}, err
	}
	var grant SSHGrant
	found := false
	for _, key := range keys {
		if key.Status != "active" {
			continue
		}
		grant, err = s.AuthorizeSSH(ctx, workspaceID, key.Fingerprint)
		if err == nil {
			found = true
			break
		}
	}
	if !found {
		return SSHConnection{}, ErrNotReady
	}
	host, port, _ := net.SplitHostPort(s.Config.SSHAddress)
	alias := "rock-" + w.ID.String()
	jump := alias + "-gateway"
	target, targetPort, _ := net.SplitHostPort(grant.Target)
	_, gatewayFP, _ := sshkey.Normalize(s.Config.SSHHostPublicKey)
	_, workspaceFP, err := sshkey.Normalize(grant.HostKey)
	if err != nil {
		return SSHConnection{}, ErrNotReady
	}
	config := fmt.Sprintf("Host %s\n  HostName %s\n  Port %s\n  User %s\n  HostKeyAlias %s\n  UserKnownHostsFile ~/.ssh/rock_known_hosts\n  StrictHostKeyChecking yes\n  IdentitiesOnly yes\n  IdentityFile ~/.ssh/id_ed25519\n\nHost %s\n  HostName %s\n  Port %s\n  User %s\n  ProxyJump %s\n  HostKeyAlias %s\n  UserKnownHostsFile ~/.ssh/rock_known_hosts\n  StrictHostKeyChecking yes\n  IdentitiesOnly yes\n  IdentityFile ~/.ssh/id_ed25519\n  ForwardAgent no\n", jump, host, port, w.ID, jump, alias, target, targetPort, grant.SSHUser, jump, alias)
	known := jump + " " + strings.TrimSpace(s.Config.SSHHostPublicKey) + "\n" + alias + " " + grant.HostKey + "\n"
	return SSHConnection{Command: "ssh -F ~/.ssh/rock_config " + alias, Config: config, KnownHosts: known, GatewayFingerprint: gatewayFP, WorkspaceFingerprint: workspaceFP}, nil
}
