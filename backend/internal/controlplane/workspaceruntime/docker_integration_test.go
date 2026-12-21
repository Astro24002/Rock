package workspaceruntime

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/workspace"
)

func TestDockerProvisioningPreservesCodeAndRejectsForeignResources(t *testing.T) {
	image := os.Getenv("ROCK_RUNTIME_TEST_IMAGE")
	if image == "" {
		t.Skip("set ROCK_RUNTIME_TEST_IMAGE to the fixture image@sha256 and ROCK_RUNTIME_TEST_PROBE to the static worker executable")
	}
	probe := os.Getenv("ROCK_RUNTIME_TEST_PROBE")
	require.NotEmpty(t, probe)
	provider, err := NewDocker("/var/run/docker.sock", "rock-runtime-check", probe)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, "git", "ls-remote", "https://github.com/octocat/Hello-World.git", "refs/heads/master")
	remote, err := command.Output()
	require.NoError(t, err)
	commit := strings.Fields(string(remote))[0]
	newInput := func() Input {
		id := uuid.New()
		now := time.Now().UTC()
		w := workspace.Workspace{ID: id, TeamID: uuid.New(), ProjectID: uuid.New(), OwnerUserID: uuid.New(), Name: "rock-runtime-check-" + id.String(), SourceBranch: "master", SourceCommit: commit, WorkBranch: "work/check", ImageReference: image, Status: workspace.StatusProvisioning, Version: 2, CreatedAt: now, UpdatedAt: now}
		return Input{Workspace: w, RepositoryURL: "https://github.com/octocat/Hello-World.git", Configuration: devenvironment.Configuration{ImageReference: image, IDEPort: 8080, IDEPath: "/", HealthcheckPath: "/healthz", SSHPort: 2222, RunUser: "1000:1000"}}
	}
	cleanup := func(in Input) {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 20*time.Second)
		defer stop()
		_ = provider.removeHelper(cleanupCtx, in.Workspace.Name+"-init", in.Workspace)
		if _, err := provider.inspect(cleanupCtx, in.Workspace.Name, in.Workspace); err == nil {
			_ = provider.json(cleanupCtx, "DELETE", "/containers/"+in.Workspace.Name+"?force=true", nil, nil)
		}
		for _, resource := range []struct{ kind, name string }{{"networks", "rock-net-" + in.Workspace.ID.String()}, {"volumes", "rock-ws-" + in.Workspace.ID.String()}} {
			var stored struct{ Labels map[string]string }
			if err := provider.json(cleanupCtx, "GET", "/"+resource.kind+"/"+resource.name, nil, &stored); err == nil && provider.owned(stored.Labels, in.Workspace) {
				_ = provider.json(cleanupCtx, "DELETE", "/"+resource.kind+"/"+resource.name, nil, nil)
			}
		}
	}
	input := newInput()
	defer cleanup(input)
	observations := []string{}
	value, err := provider.Provision(ctx, input, func(value workspace.Runtime) error { observations = append(observations, value.Phase); return nil })
	require.NoError(t, err)
	require.True(t, value.CodeReady && value.VolumeReady && value.IDEReady && value.SSHReady)
	require.Contains(t, observations, "preparing_code")
	run := func(script string) {
		var created struct{ ID string }
		require.NoError(t, provider.json(ctx, "POST", "/containers/"+value.InstanceID+"/exec", map[string]any{"Cmd": []string{"/bin/sh", "-eu", "-c", script}, "User": "1000:1000"}, &created))
		require.NoError(t, provider.json(ctx, "POST", "/exec/"+created.ID+"/start", map[string]any{"Detach": true}, nil))
		for {
			var state struct {
				Running  bool
				ExitCode int
			}
			require.NoError(t, provider.json(ctx, "GET", "/exec/"+created.ID+"/json", nil, &state))
			if !state.Running {
				require.Zero(t, state.ExitCode)
				break
			}
			require.NoError(t, delay(ctx, 100*time.Millisecond))
		}
	}
	run("test \"$(git -C /workspace rev-parse HEAD)\" = '" + commit + "'; printf keep > /workspace/user-note.txt")
	labels := provider.labels(input.Workspace)
	labels["rock.controlplane.role"] = "prepare"
	labels["rock.controlplane.attempt"] = uuid.NewString()
	var abandoned struct{ ID string }
	require.NoError(t, provider.json(ctx, "POST", "/containers/create", map[string]any{"Image": image, "Entrypoint": []string{"/bin/sh", "-c", "sleep 120"}, "Labels": labels, "HostConfig": provider.hostConfig(value.VolumeName, "rock-net-"+input.Workspace.ID.String(), true)}, &abandoned))
	defer provider.json(context.Background(), "DELETE", "/containers/"+abandoned.ID+"?force=true", nil, nil)
	require.NoError(t, provider.json(ctx, "POST", "/containers/"+abandoned.ID+"/start", nil, nil))
	second, err := provider.Provision(ctx, input, func(workspace.Runtime) error { return nil })
	require.NoError(t, err)
	require.Equal(t, value.InstanceID, second.InstanceID)
	require.Equal(t, value.VolumeName, second.VolumeName)
	_, err = provider.inspect(ctx, abandoned.ID, input.Workspace)
	require.True(t, isDockerStatus(err, 404))
	run("test \"$(cat /workspace/user-note.txt)\" = keep")
	foreign, err := NewDocker("/var/run/docker.sock", "another-control-plane", probe)
	require.NoError(t, err)
	_, err = foreign.Provision(ctx, input, func(workspace.Runtime) error { return nil })
	var failure *Failure
	require.ErrorAs(t, err, &failure)
	require.Equal(t, "WORKSPACE_RESOURCE_CONFLICT", failure.Code)
	state, err := provider.inspect(ctx, input.Workspace.Name, input.Workspace)
	require.NoError(t, err)
	require.True(t, state.State.Running)
	bad := newInput()
	defer cleanup(bad)
	bad.Configuration.SSHPort = 2223
	provider.ReadyTimeout = 4 * time.Second
	failed, err := provider.Provision(ctx, bad, func(workspace.Runtime) error { return nil })
	require.ErrorAs(t, err, &failure)
	require.Equal(t, "WORKSPACE_READINESS_TIMEOUT", failure.Code)
	require.True(t, failed.IDEReady)
	require.False(t, failed.SSHReady)
	state, err = provider.inspect(ctx, bad.Workspace.Name, bad.Workspace)
	require.NoError(t, err)
	require.False(t, state.State.Running)
}
