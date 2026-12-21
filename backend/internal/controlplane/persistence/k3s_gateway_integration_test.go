package persistence

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/sshkey"
	"rock/internal/controlplane/workspace"
	"rock/internal/controlplane/workspaceaccess"
	"rock/internal/controlplane/workspaceruntime"
)

func TestK3sSandboxGateways(t *testing.T) {
	if os.Getenv("ROCK_K3S_GATEWAY_SMOKE") != "1" {
		t.Skip("requires an isolated local K3s and the Sandbox SSH image")
	}
	options, err := workspaceruntime.LoadKubernetesOptions(os.Getenv("ROCK_WORKSPACE_KUBERNETES_CONFIG_FILE"))
	require.NoError(t, err)
	require.Equal(t, "rock-dev-workspaces", options.Namespace)
	require.Equal(t, "rock-dev-system", options.Network.AccessNamespace)
	require.Contains(t, []string{"https://127.0.0.1:6443", "https://localhost:6443"}, os.Getenv("ROCK_K8S_API_URL"))
	reader := os.Getenv("ROCK_K3S_READER_TOKEN_FILE")
	require.NotEmpty(t, reader)
	provider := workspaceruntime.PlatformKubernetes{Options: options}
	repo, w, now := runtimeFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	image := os.Getenv("ROCK_K3S_SMOKE_IMAGE")
	commit := os.Getenv("ROCK_K3S_SMOKE_COMMIT")
	cfg := devenvironment.Configuration{ImageReference: image, SSHUser: "coder", SSHPort: 2222}
	require.NoError(t, cfg.Normalize())
	env := devenvironment.Environment{ID: uuid.New(), Scope: devenvironment.ScopePlatform, Slug: "k3s-smoke", Name: "K3s smoke", CreatedAt: now}
	require.NoError(t, repo.CreateDevelopmentEnvironment(ctx, env))
	version := devenvironment.Version{ID: uuid.New(), EnvironmentID: env.ID, Name: "v1", Configuration: cfg, CreatedByUserID: w.OwnerUserID, CreatedAt: now}
	require.NoError(t, repo.CreateDevelopmentEnvironmentVersion(ctx, version))
	require.NoError(t, repo.db.Model(&projectRow{}).Where("id = ?", w.ProjectID.String()).Updates(map[string]any{"repository_url": "https://github.com/octocat/Hello-World.git", "default_branch": "master"}).Error)
	require.NoError(t, repo.db.Model(&workspaceRow{}).Where("id = ?", w.ID.String()).Updates(map[string]any{"source_branch": "master", "source_commit": commit, "image_reference": image, "environment_version_id": version.ID.String()}).Error)
	t.Logf("Sandbox resource: rock-ws-%s", w.ID)
	workspaceID := w.ID
	t.Cleanup(func() {
		current, err := repo.FindWorkspace(context.Background(), workspaceID)
		if err != nil || current.Runtime.VolumeUID == "" {
			return
		}
		_, err = provider.ChangeLifecycle(context.Background(), workspaceruntime.Input{Workspace: current}, workspace.ActionRecycle, func(workspace.Runtime) error { return nil })
		if err != nil {
			t.Errorf("Sandbox cleanup requires inspection: %v", err)
		}
	})
	userKey, gatewayKey := sshTestSigner(t), sshTestSigner(t)
	public, fingerprint, err := sshkey.Normalize(string(ssh.MarshalAuthorizedKey(userKey.PublicKey())))
	require.NoError(t, err)
	key := sshkey.Key{ID: uuid.New(), UserID: w.OwnerUserID, Name: "sandbox-smoke", PublicKey: public, Fingerprint: fingerprint, CreatedAt: now}
	require.NoError(t, repo.CreateSSHKey(ctx, key))
	worker := workspaceruntime.Worker{Store: repo, Provider: provider}
	require.NoError(t, worker.RunOnce(ctx))
	w, err = repo.FindWorkspace(ctx, w.ID)
	require.NoError(t, err)
	require.Equal(t, workspace.StatusReady, w.Status, w.Runtime.ErrorCode)
	require.NoError(t, provider.ReconcileSSH(ctx, repo))
	w, err = repo.FindWorkspace(ctx, w.ID)
	require.NoError(t, err)
	require.Contains(t, w.Runtime.SSHKeyFingerprints, fingerprint)
	host, _, _, _, err := ssh.ParseAuthorizedKey([]byte(w.Runtime.SSHHostKey))
	require.NoError(t, err)

	// The actual gateway and all subsequent read-only resolution use only the reader token.
	t.Setenv("ROCK_K8S_TOKEN_FILE", reader)
	service := &workspaceaccess.Service{Store: repo, Config: workspaceaccess.Config{
		URLTemplate: "http://{workspace_id}.localhost:8093", ControlOrigin: "http://127.0.0.1:8090", Namespace: "test",
		KubernetesRuntime: &options, SSHAddress: "127.0.0.1:2223", SSHHostPublicKey: string(ssh.MarshalAuthorizedKey(gatewayKey.PublicKey())),
	}}
	ticket, err := service.Issue(ctx, w.OwnerUserID, w.TeamID, w.ProjectID, w.ID, time.Now().Add(10*time.Minute))
	require.NoError(t, err)
	_, session, err := service.Exchange(ctx, w.ID, ticket.Ticket)
	require.NoError(t, err)
	web := httptest.NewServer(workspaceaccess.NewGateway(service))
	defer web.Close()
	origin, err := url.Parse(service.Config.Origin(w.ID))
	require.NoError(t, err)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, web.URL+"/healthz", nil)
	require.NoError(t, err)
	request.Host = origin.Host
	request.AddCookie(&http.Cookie{Name: "rock_ide_" + strings.ReplaceAll(w.ID.String(), "-", ""), Value: session})
	response, err := web.Client().Do(request)
	require.NoError(t, err)
	response.Body.Close()
	require.Equal(t, http.StatusOK, response.StatusCode)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	gateway := &workspaceaccess.SSHGateway{Service: service, HostKey: gatewayKey, RecheckInterval: time.Second}
	done := make(chan error, 1)
	go func() { done <- gateway.Serve(ctx, listener) }()
	defer func() { cancel(); require.NoError(t, <-done) }()
	outerConfig := &ssh.ClientConfig{User: w.ID.String(), Auth: []ssh.AuthMethod{ssh.PublicKeys(userKey)}, HostKeyCallback: ssh.FixedHostKey(gatewayKey.PublicKey()), Timeout: 5 * time.Second}
	innerConfig := &ssh.ClientConfig{User: "coder", Auth: []ssh.AuthMethod{ssh.PublicKeys(userKey)}, HostKeyCallback: ssh.FixedHostKey(host)}
	var outer, inner *ssh.Client
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		require.NoError(t, provider.ReconcileHealth(ctx, repo))
		outer, err = ssh.Dial("tcp", listener.Addr().String(), outerConfig)
		if err == nil {
			stream, dialErr := outer.Dial("tcp", w.Name+":2222")
			if dialErr == nil {
				attempt := outer
				timer := time.AfterFunc(8*time.Second, func() { _ = attempt.Close() })
				conn, channels, requests, connectErr := ssh.NewClientConn(stream, w.Name+":2222", innerConfig)
				timer.Stop()
				err = connectErr
				if err == nil {
					inner = ssh.NewClient(conn, channels, requests)
					break
				}
				_ = stream.Close()
			} else {
				err = dialErr
			}
			_ = outer.Close()
		}
		time.Sleep(time.Second)
	}
	require.NotNil(t, inner, "SSH through Rock Gateway: %v", err)
	defer outer.Close()
	defer inner.Close()
	terminal, err := inner.NewSession()
	require.NoError(t, err)
	output, err := terminal.Output("printf rock-k3s-gateway")
	require.NoError(t, err)
	require.Equal(t, "rock-k3s-gateway", string(output))
	_ = terminal.Close()
	require.NoError(t, repo.RevokeSSHKey(ctx, w.OwnerUserID, key.ID, time.Now().UTC()))
	closed := make(chan error, 1)
	go func() { closed <- outer.Wait() }()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("gateway did not disconnect revoked public key")
	}
	denied, err := ssh.Dial("tcp", listener.Addr().String(), outerConfig)
	if denied != nil {
		_ = denied.Close()
	}
	require.Error(t, err)
	t.Log("real Web IDE HTTP proxy, SSH proxy jump, command and revocation verified using scoped K3s credentials")
}
