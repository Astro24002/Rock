package persistence

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/sshkey"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/workspace"
	"rock/internal/controlplane/workspaceaccess"
	"rock/internal/controlplane/workspaceruntime"
)

func sshTestSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := ssh.NewSignerFromKey(key)
	require.NoError(t, err)
	return signer
}

func TestWorkspaceSSHKeysExcludeOtherDevelopersExpiredMembersAndDisabledUsers(t *testing.T) {
	repo, w, now := runtimeFixture(t)
	ctx := context.Background()
	other := seedUser(t, repo.db, identity.UserStatusActive, "other-ssh@example.com")
	seedMembership(t, repo.db, other.ID, w.TeamID.String(), team.RoleDeveloper, team.MembershipStatusActive, now.Add(-time.Hour), nil)
	signer := sshTestSigner(t)
	public, fingerprint, err := sshkey.Normalize(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	require.NoError(t, err)
	key := sshkey.Key{ID: uuid.New(), UserID: uuid.MustParse(other.ID), Name: "other", PublicKey: public, Fingerprint: fingerprint, CreatedAt: now}
	require.NoError(t, repo.CreateSSHKey(ctx, key))
	values, err := repo.WorkspaceSSHKeys(ctx, w)
	require.NoError(t, err)
	require.Empty(t, values)
	require.NoError(t, repo.db.Model(&membershipRow{}).Where("user_id = ?", other.ID).Update("role", team.RoleAdmin).Error)
	values, err = repo.WorkspaceSSHKeys(ctx, w)
	require.NoError(t, err)
	require.Len(t, values, 1)
	require.NoError(t, repo.db.Model(&userRow{}).Where("id = ?", other.ID).Update("status", identity.UserStatusDisabled).Error)
	values, err = repo.WorkspaceSSHKeys(ctx, w)
	require.NoError(t, err)
	require.Empty(t, values)
	require.NoError(t, repo.db.Model(&userRow{}).Where("id = ?", other.ID).Update("status", identity.UserStatusActive).Error)
	require.NoError(t, repo.db.Model(&membershipRow{}).Where("user_id = ?", other.ID).Update("expires_at", now.Add(-time.Minute)).Error)
	values, err = repo.WorkspaceSSHKeys(ctx, w)
	require.NoError(t, err)
	require.Empty(t, values)
}

func TestWorkspaceSSHSyncCannotOverwriteAcceptedPause(t *testing.T) {
	repo, _, w := accessFixture(t)
	ctx := context.Background()
	require.NoError(t, repo.QueueWorkspaceAction(ctx, w, w.Version, workspace.ActionPause, time.Now().UTC()))
	require.ErrorIs(t, repo.SaveWorkspaceSSH(ctx, w, workspace.Runtime{SSHHostKey: "stale", SSHKeyFingerprints: []string{"stale"}}), ErrWorkspaceVersionConflict)
	current, err := repo.FindWorkspace(ctx, w.ID)
	require.NoError(t, err)
	require.Equal(t, workspace.StatusPausing, current.Status)
	require.NotEmpty(t, current.Runtime.AccessGeneration)
	require.Empty(t, current.Runtime.SSHHostKey)
}

func TestSSHGatewayRestrictsTargetAndDisconnectsOnRevocation(t *testing.T) {
	for _, reason := range []string{"key", "membership", "generation", "pause", "health", "kubernetes-key", "kubernetes-address", "kubernetes-dial-race"} {
		t.Run(reason, func(t *testing.T) {
			repo, service, w := accessFixture(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			signer, host := sshTestSigner(t), sshTestSigner(t)
			public, fingerprint, err := sshkey.Normalize(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
			require.NoError(t, err)
			key := sshkey.Key{ID: uuid.New(), UserID: w.OwnerUserID, Name: "test", PublicKey: public, Fingerprint: fingerprint, CreatedAt: time.Now().UTC()}
			require.NoError(t, repo.CreateSSHKey(ctx, key))
			env := devenvironment.Environment{ID: uuid.New(), Scope: devenvironment.ScopePlatform, Slug: "ssh", Name: "SSH", CreatedAt: time.Now().UTC()}
			require.NoError(t, repo.CreateDevelopmentEnvironment(ctx, env))
			cfg := devenvironment.Configuration{ImageReference: w.ImageReference, SSHUser: "coder", SSHPort: 2222}
			require.NoError(t, cfg.Normalize())
			version := devenvironment.Version{ID: uuid.New(), EnvironmentID: env.ID, Name: "v1", Configuration: cfg, CreatedByUserID: w.OwnerUserID, CreatedAt: time.Now().UTC()}
			require.NoError(t, repo.CreateDevelopmentEnvironmentVersion(ctx, version))
			w.EnvironmentVersionID = &version.ID
			w.Runtime.SSHHostKey = public
			w.Runtime.SSHKeyFingerprints = []string{fingerprint}
			var changed atomic.Bool
			dialTarget := w.Name + ":2222"
			if strings.HasPrefix(reason, "kubernetes-") {
				w.Runtime.Backend, w.Runtime.Namespace, w.Runtime.GatewayNamespace = "kubernetes", "rock-development", "rock-development"
				w.Runtime.InstanceID, w.Runtime.VolumeUID, w.Runtime.NetworkPolicyUID, w.Runtime.SSHConfigUID = uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
				service.Config.KubernetesRuntime = &workspaceruntime.KubernetesOptions{Namespace: w.Runtime.Namespace}
				service.KubernetesSSHResolver = kubeSSHResolver(func(_ context.Context, resolved workspace.Workspace, _ devenvironment.Configuration) (string, error) {
					if resolved.Runtime.InstanceID != w.Runtime.InstanceID {
						return "", workspaceaccess.ErrNotReady
					}
					if changed.Load() {
						return "10.20.30.41", nil
					}
					return "10.20.30.40", nil
				})
				dialTarget = "10.20.30.40:2222"
			}
			require.NoError(t, repo.db.Model(&workspaceRow{}).Where("id = ?", w.ID.String()).Updates(map[string]any{"environment_version_id": version.ID.String(), "runtime_details": accessRuntimeJSON(t, w.Runtime)}).Error)
			service.Config.SSHAddress = "127.0.0.1:2223"
			service.Config.SSHHostPublicKey = string(ssh.MarshalAuthorizedKey(host.PublicKey()))
			keys, err := repo.WorkspaceSSHKeys(ctx, w)
			require.NoError(t, err)
			require.Len(t, keys, 1)
			info, err := service.SSHConnection(ctx, w.OwnerUserID, w.TeamID, w.ProjectID, w.ID)
			require.NoError(t, err)
			require.Contains(t, info.Config, "StrictHostKeyChecking yes")
			require.Contains(t, info.KnownHosts, public)
			require.Contains(t, info.Config, "HostName "+w.Name+"\n")
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			echo, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			defer echo.Close()
			go func() {
				conn, err := echo.Accept()
				if err == nil {
					defer conn.Close()
					_, _ = io.Copy(conn, conn)
				}
			}()
			gateway := &workspaceaccess.SSHGateway{Service: service, HostKey: host, RecheckInterval: 20 * time.Millisecond, DialContext: func(ctx context.Context, network, target string) (net.Conn, error) {
				require.Equal(t, dialTarget, target)
				conn, err := (&net.Dialer{}).DialContext(ctx, network, echo.Addr().String())
				if reason == "kubernetes-dial-race" {
					changed.Store(true)
				}
				return conn, err
			}}
			done := make(chan error, 1)
			go func() { done <- gateway.Serve(ctx, listener) }()
			defer func() { cancel(); require.NoError(t, <-done) }()
			client, err := ssh.Dial("tcp", listener.Addr().String(), &ssh.ClientConfig{User: w.ID.String(), Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, HostKeyCallback: ssh.FixedHostKey(host.PublicKey()), Timeout: time.Second})
			require.NoError(t, err)
			defer client.Close()
			_, err = client.NewSession()
			require.Error(t, err)
			_, err = client.Dial("tcp", "database:3306")
			require.Error(t, err)
			stream, err := client.Dial("tcp", w.Name+":2222")
			if reason == "kubernetes-dial-race" {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			defer stream.Close()
			_, err = stream.Write([]byte("hello"))
			require.NoError(t, err)
			data := make([]byte, 5)
			_, err = io.ReadFull(stream, data)
			require.NoError(t, err)
			require.Equal(t, "hello", string(data))
			switch reason {
			case "health":
				now := time.Now().UTC()
				w.Runtime.Health = &workspace.Health{Status: "degraded", CheckedAt: &now}
				w.Runtime.IDEReady = false
				require.NoError(t, repo.db.Model(&workspaceRow{}).Where("id = ?", w.ID.String()).Update("runtime_details", accessRuntimeJSON(t, w.Runtime)).Error)
				require.False(t, service.Available(w, w.OwnerUserID, team.RoleDeveloper))
				_, err := service.AuthorizeSSH(ctx, w.ID, fingerprint)
				require.NoError(t, err, "SSH remains available to repair an unhealthy IDE")
				w.Runtime.SSHReady = false
				require.NoError(t, repo.db.Model(&workspaceRow{}).Where("id = ?", w.ID.String()).Update("runtime_details", accessRuntimeJSON(t, w.Runtime)).Error)
			case "key", "kubernetes-key":
				require.NoError(t, repo.RevokeSSHKey(ctx, w.OwnerUserID, key.ID, time.Now().UTC()))
			case "kubernetes-address":
				changed.Store(true)
			case "membership":
				require.NoError(t, repo.db.Model(&membershipRow{}).Where("user_id = ?", w.OwnerUserID.String()).Update("status", "revoked").Error)
			case "generation":
				w.Runtime.AccessGeneration = uuid.NewString()
				require.NoError(t, repo.db.Model(&workspaceRow{}).Where("id = ?", w.ID.String()).Update("runtime_details", accessRuntimeJSON(t, w.Runtime)).Error)
			case "pause":
				require.NoError(t, repo.db.Model(&workspaceRow{}).Where("id = ?", w.ID.String()).Update("status", workspace.StatusPaused).Error)
			}
			closed := make(chan error, 1)
			go func() { closed <- client.Wait() }()
			select {
			case <-closed:
			case <-time.After(3 * time.Second):
				t.Fatal("revoked SSH connection remained open")
			}
		})
	}
}

type kubeSSHResolver func(context.Context, workspace.Workspace, devenvironment.Configuration) (string, error)

func (f kubeSSHResolver) ResolveSSHAddress(ctx context.Context, w workspace.Workspace, cfg devenvironment.Configuration) (string, error) {
	return f(ctx, w, cfg)
}
