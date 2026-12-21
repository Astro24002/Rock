package workspaceruntime

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/sshkey"
	"rock/internal/controlplane/workspace"
)

// This test allocates real resources only when explicitly enabled. The local
// administrator is responsible for inspecting and removing the retained PVC.
func TestK3sWorkspaceLifecycle(t *testing.T) {
	if os.Getenv("ROCK_K3S_SMOKE") != "1" {
		t.Skip("requires the isolated local K3s development environment")
	}
	options, err := LoadKubernetesOptions(os.Getenv("ROCK_WORKSPACE_KUBERNETES_CONFIG_FILE"))
	require.NoError(t, err)
	require.Equal(t, "rock-dev-workspaces", options.Namespace)
	require.Equal(t, "rock-dev-system", options.Network.AccessNamespace)
	require.Contains(t, []string{"https://127.0.0.1:6443", "https://localhost:6443"}, os.Getenv("ROCK_K8S_API_URL"))
	k, err := (PlatformKubernetes{Options: options}).provider()
	require.NoError(t, err)
	t.Cleanup(func() { clear(k.Token) })
	k.ReadyTimeout = 2 * time.Minute
	image := os.Getenv("ROCK_K3S_SMOKE_IMAGE")
	require.True(t, devenvironment.ValidImageReference(image))
	now := time.Now().UTC()
	w := workspace.Workspace{
		ID: uuid.New(), TeamID: uuid.New(), ProjectID: uuid.New(), OwnerUserID: uuid.New(), Name: "rock-k3s-smoke",
		SourceBranch: "master", SourceCommit: os.Getenv("ROCK_K3S_SMOKE_COMMIT"), WorkBranch: "rock-smoke",
		ImageReference: image, Status: workspace.StatusProvisioning, Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, w.Validate())
	in := Input{Workspace: w, RepositoryURL: "https://github.com/octocat/Hello-World.git", Configuration: devenvironment.Configuration{
		ImageReference: image, SSHPort: 2222,
		StartupCommand: []string{"/bin/sh", "-ec", "printf '%s\\n' started >> /workspace/.rock-smoke-starts; exec /runtime-fixture"},
	}}
	if os.Getenv("ROCK_K3S_SMOKE_CODE_SERVER") == "1" {
		in.Configuration.StartupCommand[2] = "printf '%s\\n' started >> /workspace/.rock-smoke-starts; exec /usr/local/bin/rock-workspace-start"
		in.Configuration.SSHUser = "coder"
	}
	sshSmoke := os.Getenv("ROCK_K3S_SMOKE_SSH") == "1"
	if sshSmoke {
		require.Equal(t, "coder", in.Configuration.SSHUser)
	}
	t.Logf("Workspace resource: rock-ws-%s", w.ID)
	observe := func(value workspace.Runtime) error {
		in.Workspace.Runtime = value
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	if os.Getenv("ROCK_K3S_SMOKE_KEEP") != "1" {
		t.Cleanup(func() {
			if in.Workspace.Runtime.VolumeUID != "" && in.Workspace.Runtime.Phase != "recycled" {
				_, err := k.ChangeLifecycle(context.Background(), in, workspace.ActionRecycle, observe)
				if err != nil {
					t.Logf("cleanup requires administrator inspection: %v", err)
				}
			}
		})
	}
	first, err := k.Provision(ctx, in, observe)
	require.NoError(t, err)
	require.True(t, first.VolumeReady && first.CodeReady && first.IDEReady && first.SSHReady)
	require.Equal(t, "healthy", k.CheckHealth(ctx, in).Health.Status)
	t.Logf("created Pod UID %s, PVC UID %s", first.InstanceID, first.VolumeUID)
	var initialHost string
	if sshSmoke {
		in.Workspace.Status = workspace.StatusReady
		key, signer := k3sTestSSHKey(t, w.OwnerUserID)
		value, err := k.SyncSSH(ctx, in, []sshkey.Key{key})
		require.NoError(t, err)
		require.NoError(t, observe(value))
		initialHost = value.SSHHostKey
		address, err := k.ResolveSSHAddress(ctx, in.Workspace, in.Configuration)
		require.NoError(t, err)
		target := net.JoinHostPort(address, strconv.Itoa(in.Configuration.SSHPort))
		k3sRequireSSHLogin(t, target, initialHost, signer)
		value, err = k.SyncSSH(ctx, in, nil)
		require.NoError(t, err)
		require.NoError(t, observe(value))
		require.Empty(t, value.SSHKeyFingerprints)
		require.Eventually(t, func() bool {
			client, err := k3sSSHDial(target, initialHost, signer)
			if client != nil {
				_ = client.Close()
			}
			return err != nil && strings.Contains(err.Error(), "unable to authenticate")
		}, 2*time.Minute, time.Second, "removed public key must stop authenticating after the projected volume is updated")
		t.Log("real SSH login and revoked-key denial verified")
	}
	paused, err := k.ChangeLifecycle(ctx, in, workspace.ActionPause, observe)
	require.NoError(t, err)
	require.Empty(t, paused.InstanceID)
	require.Equal(t, first.VolumeUID, paused.VolumeUID)
	resumed, err := k.ChangeLifecycle(ctx, in, workspace.ActionResume, observe)
	require.NoError(t, err)
	require.Equal(t, first.VolumeUID, resumed.VolumeUID)
	require.NotEqual(t, first.InstanceID, resumed.InstanceID)
	require.True(t, resumed.IDEReady && resumed.SSHReady)
	t.Logf("resumed Pod UID %s, original PVC retained", resumed.InstanceID)
	if sshSmoke {
		require.Empty(t, paused.SSHConfigUID)
		require.NotEmpty(t, resumed.SSHConfigUID)
		require.NotEqual(t, first.SSHConfigUID, resumed.SSHConfigUID)
		key, signer := k3sTestSSHKey(t, w.OwnerUserID)
		value, err := k.SyncSSH(ctx, in, []sshkey.Key{key})
		require.NoError(t, err)
		require.NoError(t, observe(value))
		require.Equal(t, initialHost, value.SSHHostKey)
		address, err := k.ResolveSSHAddress(ctx, in.Workspace, in.Configuration)
		require.NoError(t, err)
		k3sRequireSSHLogin(t, net.JoinHostPort(address, strconv.Itoa(in.Configuration.SSHPort)), initialHost, signer)
		t.Log("resumed Sandbox retained SSH host key and accepted new public key")
	}
	if os.Getenv("ROCK_K3S_SMOKE_KEEP") == "1" {
		return
	}
	final, err := k.ChangeLifecycle(ctx, in, workspace.ActionRecycle, observe)
	require.NoError(t, err)
	require.Equal(t, "recycled", final.Phase)
	require.Equal(t, first.VolumeUID, final.VolumeUID)
}

func k3sTestSSHKey(t *testing.T, user uuid.UUID) (sshkey.Key, ssh.Signer) {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := ssh.NewSignerFromKey(private)
	require.NoError(t, err)
	public, fingerprint, err := sshkey.Normalize(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	require.NoError(t, err)
	return sshkey.Key{ID: uuid.New(), UserID: user, Name: "k3s-smoke", PublicKey: public, Fingerprint: fingerprint, Status: "active", CreatedAt: time.Now().UTC()}, signer
}

func k3sSSHDial(target, host string, signer ssh.Signer) (*ssh.Client, error) {
	public, _, _, _, err := ssh.ParseAuthorizedKey([]byte(host))
	if err != nil {
		return nil, err
	}
	conn, err := net.DialTimeout("tcp", target, 2*time.Second)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	c, channels, requests, err := ssh.NewClientConn(conn, target, &ssh.ClientConfig{User: "coder", Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, HostKeyCallback: ssh.FixedHostKey(public)})
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return ssh.NewClient(c, channels, requests), nil
}

func k3sRequireSSHLogin(t *testing.T, address, host string, signer ssh.Signer) {
	t.Helper()
	var client *ssh.Client
	var err error
	deadline := time.Now().Add(2 * time.Minute)
	for {
		client, err = k3sSSHDial(address, host, signer)
		if err == nil || !time.Now().Before(deadline) {
			break
		}
		if !strings.Contains(err.Error(), "unable to authenticate") {
			t.Logf("SSH handshake error: %v", err)
		}
		time.Sleep(time.Second)
	}
	require.NoError(t, err, "authorized key must authenticate after the projected volume is updated")
	defer client.Close()
	session, err := client.NewSession()
	require.NoError(t, err)
	defer session.Close()
	output, err := session.Output("printf rock-sandbox-ssh")
	require.NoError(t, err)
	require.Equal(t, "rock-sandbox-ssh", string(output))
}
