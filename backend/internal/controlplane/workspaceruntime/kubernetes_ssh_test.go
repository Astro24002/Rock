package workspaceruntime

import (
	"context"
	"net"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"rock/internal/controlplane/workspace"
)

func TestKubernetesSSHConfigLifecycle(t *testing.T) {
	k, cluster, in := kubeRuntimeFixture(t)
	in.Configuration.SSHUser = "coder"
	observe := func(value workspace.Runtime) error { in.Workspace.Runtime = value; return nil }
	first, err := k.Provision(context.Background(), in, observe)
	require.NoError(t, err)
	require.NotEmpty(t, first.SSHConfigUID)
	in.Workspace.Status = workspace.StatusReady
	address, err := k.ResolveSSHAddress(context.Background(), in.Workspace, in.Configuration)
	require.NoError(t, err)
	require.Equal(t, "10.20.30.40", address)
	client, err := k.client()
	require.NoError(t, err)
	defer client.CloseIdleConnections()
	key, _ := k3sTestSSHKey(t, in.Workspace.OwnerUserID)
	contents := "restrict,pty " + key.PublicKey + "\n"
	uid, err := k.ensureSSHConfig(context.Background(), client, in.Workspace, contents, false)
	require.NoError(t, err)
	require.Equal(t, first.SSHConfigUID, uid)
	cluster.mu.Lock()
	require.Equal(t, contents, cluster.sshConfig.Data["authorized_keys"])
	require.Empty(t, cluster.pod.Spec.InitContainers[0].Env[0]["valueFrom"])
	require.Equal(t, true, cluster.pod.Spec.Containers[0].VolumeMounts[1]["readOnly"])
	require.Equal(t, sshKeysPath, cluster.pod.Spec.Containers[0].Env[0]["value"])
	cluster.mu.Unlock()
	paused, err := k.ChangeLifecycle(context.Background(), in, workspace.ActionPause, observe)
	require.NoError(t, err)
	require.Empty(t, paused.SSHConfigUID)
	resumed, err := k.ChangeLifecycle(context.Background(), in, workspace.ActionResume, observe)
	require.NoError(t, err)
	require.NotEqual(t, first.SSHConfigUID, resumed.SSHConfigUID)
	require.Equal(t, first.VolumeUID, resumed.VolumeUID)
	_, err = k.ChangeLifecycle(context.Background(), in, workspace.ActionRecycle, observe)
	require.NoError(t, err)
	cluster.mu.Lock()
	defer cluster.mu.Unlock()
	require.Equal(t, 2, cluster.sshConfigCreates)
	require.Equal(t, 1, cluster.sshConfigUpdates)
	require.Equal(t, 2, cluster.sshConfigDeletes)
}

func TestKubernetesSSHRejectsReplacementConfig(t *testing.T) {
	k, cluster, in := kubeRuntimeFixture(t)
	in.Configuration.SSHUser = "coder"
	observe := func(value workspace.Runtime) error { in.Workspace.Runtime = value; return nil }
	_, err := k.Provision(context.Background(), in, observe)
	require.NoError(t, err)
	in.Workspace.Status = workspace.StatusReady
	cluster.mu.Lock()
	cluster.sshConfig.Metadata.UID = uuid.NewString()
	cluster.mu.Unlock()
	_, err = k.ResolveSSHAddress(context.Background(), in.Workspace, in.Configuration)
	require.Error(t, err)
	_, err = k.ChangeLifecycle(context.Background(), in, workspace.ActionRecycle, observe)
	require.EqualError(t, err, "WORKSPACE_RESOURCE_CONFLICT")
	cluster.mu.Lock()
	defer cluster.mu.Unlock()
	require.Zero(t, cluster.sshConfigDeletes)
	require.NotEmpty(t, cluster.sshConfig.Metadata.UID)
}

func TestKubernetesSSHConfigCreateResponseLost(t *testing.T) {
	k, cluster, in := kubeRuntimeFixture(t)
	in.Configuration.SSHUser = "coder"
	cluster.loseSSHConfigCreate = true
	observe := func(value workspace.Runtime) error { in.Workspace.Runtime = value; return nil }
	_, err := k.Provision(context.Background(), in, observe)
	require.EqualError(t, err, "WORKSPACE_SSH_KEY_SYNC_FAILED")
	require.Empty(t, in.Workspace.Runtime.SSHConfigUID)
	value, err := k.Provision(context.Background(), in, observe)
	require.NoError(t, err)
	cluster.mu.Lock()
	defer cluster.mu.Unlock()
	require.Equal(t, cluster.sshConfig.Metadata.UID, value.SSHConfigUID)
	require.Equal(t, 1, cluster.sshConfigCreates)
	require.Equal(t, 1, cluster.podCreates)
}

func TestSandboxHostKeyObservedWithoutUserAuthentication(t *testing.T) {
	key, signer := k3sTestSSHKey(t, uuid.New())
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	auth := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		config := &ssh.ServerConfig{PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
			auth <- struct{}{}
			return nil, nil
		}}
		config.AddHostKey(signer)
		server, _, _, _ := ssh.NewServerConn(conn, config)
		if server != nil {
			_ = server.Close()
		}
	}()
	host, err := sandboxHostKey(context.Background(), listener.Addr().String(), "coder")
	require.NoError(t, err)
	require.Equal(t, key.PublicKey, host)
	<-done
	require.Empty(t, auth)
}
