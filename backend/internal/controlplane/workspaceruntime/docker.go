package workspaceruntime

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"rock/internal/controlplane/workspace"
)

const namespaceLabel = "rock.controlplane.namespace"
const workspaceLabel = "rock.controlplane.workspace"

// Docker uses the versioned Engine API over a local Unix socket. Workspace
// containers never receive this socket or a published host port.
type Docker struct {
	client              *http.Client
	namespace           string
	probe               []byte
	ReadyTimeout        time.Duration
	GatewayContainer    string
	RegistryPrefix      string
	GitHelperImage      string
	GitCredentials      GitCredentialSource
	RegistryCredentials RegistryCredentialSource
	ModelCredentials    ModelCredentialSource
}

func NewDocker(socketPath, namespace, executable string) (*Docker, error) {
	if !filepath.IsAbs(socketPath) || !regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`).MatchString(namespace) {
		return nil, errors.New("runtime requires an absolute socket path and a valid namespace")
	}
	probe, err := os.ReadFile(executable)
	if err != nil {
		return nil, errors.New("read runtime probe executable")
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socketPath)
	}}
	return &Docker{client: &http.Client{Transport: transport}, namespace: namespace, probe: probe, ReadyTimeout: 90 * time.Second}, nil
}

type dockerFailure struct {
	Status int
	Method string
	Path   string
	Detail string
}

func (e *dockerFailure) Error() string {
	return fmt.Sprintf("Docker API status %d for %s %s: %s", e.Status, e.Method, e.Path, e.Detail)
}

func (d *Docker) request(ctx context.Context, method, path string, body io.Reader, kind string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, "http://docker/v1.45"+path, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		request.Header.Set("Content-Type", kind)
	}
	response, err := d.client.Do(request)
	if err != nil {
		return nil, Fail("WORKSPACE_DOCKER_UNAVAILABLE")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var detail struct{ Message string }
		_ = json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&detail)
		response.Body.Close()
		return nil, &dockerFailure{Status: response.StatusCode, Method: method, Path: strings.Split(path, "?")[0], Detail: detail.Message}
	}
	return response, nil
}

func (d *Docker) json(ctx context.Context, method, path string, body, output any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	response, err := d.request(ctx, method, path, reader, "application/json")
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if output != nil {
		return json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(output)
	}
	_, err = io.Copy(io.Discard, io.LimitReader(response.Body, 8<<20))
	return err
}

func isDockerStatus(err error, status int) bool {
	var failure *dockerFailure
	return errors.As(err, &failure) && failure.Status == status
}

func (d *Docker) labels(w workspace.Workspace) map[string]string {
	return map[string]string{namespaceLabel: d.namespace, workspaceLabel: w.ID.String()}
}
func (d *Docker) owned(labels map[string]string, w workspace.Workspace) bool {
	return labels[namespaceLabel] == d.namespace && labels[workspaceLabel] == w.ID.String()
}

func (d *Docker) ownsRuntime(runtime workspace.Runtime) bool {
	owner := runtime.OwnershipNamespace()
	return (runtime.Backend == "" || runtime.Backend == "docker") &&
		(owner == "" || owner == d.namespace) && runtime.VolumeUID == ""
}

type containerState struct {
	ID     string
	Config struct {
		Image  string
		Labels map[string]string
	}
	State  struct{ Running bool }
	Mounts []struct{ Type, Name, Destination string }
}

func (d *Docker) inspect(ctx context.Context, name string, w workspace.Workspace) (containerState, error) {
	var state containerState
	err := d.json(ctx, "GET", "/containers/"+url.PathEscape(name)+"/json", nil, &state)
	if err == nil && (!d.owned(state.Config.Labels, w) || state.Config.Image != w.ImageReference) {
		return state, Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	return state, err
}

func (d *Docker) image(ctx context.Context, reference string) error {
	// Qualified repository names must prove anonymous access even when another
	// team's private pull already populated the shared Engine cache.
	if strings.Contains(strings.Split(reference, "@")[0], "/") {
		return d.pullImage(ctx, reference, "e30=")
	}
	var cached struct{ RepoDigests []string }
	err := d.json(ctx, "GET", "/images/"+url.PathEscape(reference)+"/json", nil, &cached)
	if err == nil {
		for _, digest := range cached.RepoDigests {
			if strings.Contains(strings.Split(digest, "@")[0], "/") {
				return d.pullImage(ctx, reference, "e30=")
			}
		}
		return nil
	}
	if !isDockerStatus(err, 404) {
		return err
	}
	return d.pullImage(ctx, reference, "e30=")
}

func (d *Docker) pullImage(ctx context.Context, reference, authorization string) error {
	request, err := http.NewRequestWithContext(ctx, "POST", "http://docker/v1.45/images/create?fromImage="+url.QueryEscape(reference), nil)
	if err != nil {
		return Fail("WORKSPACE_IMAGE_PULL_FAILED")
	}
	request.Header.Set("X-Registry-Auth", authorization)
	defer request.Header.Del("X-Registry-Auth")
	response, err := d.client.Do(request)
	if err != nil {
		return Fail("WORKSPACE_IMAGE_PULL_FAILED")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return Fail("WORKSPACE_IMAGE_PULL_FAILED")
	}
	decoder := json.NewDecoder(response.Body)
	for {
		var event struct{ Error string }
		err = decoder.Decode(&event)
		if err == io.EOF {
			return nil
		}
		if err != nil || event.Error != "" {
			return Fail("WORKSPACE_IMAGE_PULL_FAILED")
		}
	}
}

func (d *Docker) ensureResources(ctx context.Context, in Input, volume, network string) error {
	var storedVolume struct{ Labels map[string]string }
	err := d.json(ctx, "GET", "/volumes/"+volume, nil, &storedVolume)
	if isDockerStatus(err, 404) {
		err = d.json(ctx, "POST", "/volumes/create", map[string]any{"Name": volume, "Labels": d.labels(in.Workspace)}, &storedVolume)
	}
	if err != nil {
		return err
	}
	if !d.owned(storedVolume.Labels, in.Workspace) {
		return Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	var storedNetwork struct{ Labels map[string]string }
	err = d.json(ctx, "GET", "/networks/"+network, nil, &storedNetwork)
	if isDockerStatus(err, 404) {
		err = d.json(ctx, "POST", "/networks/create", map[string]any{"Name": network, "Driver": "bridge", "Labels": d.labels(in.Workspace)}, nil)
		if err == nil {
			err = d.json(ctx, "GET", "/networks/"+network, nil, &storedNetwork)
		}
	}
	if err != nil {
		return err
	}
	if !d.owned(storedNetwork.Labels, in.Workspace) {
		return Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	return nil
}

func (d *Docker) hostConfig(volume, network string, init bool) map[string]any {
	value := map[string]any{
		"Mounts":      []map[string]any{{"Type": "volume", "Source": volume, "Target": "/workspace"}},
		"NetworkMode": network, "CapDrop": []string{"ALL"}, "SecurityOpt": []string{"no-new-privileges:true"},
		"Memory": int64(2 << 30), "NanoCpus": int64(1_000_000_000), "PidsLimit": 512,
		"LogConfig": map[string]any{"Type": "json-file", "Config": map[string]string{"max-size": "10m", "max-file": "2"}},
	}
	if init {
		value["CapAdd"] = []string{"CHOWN", "FOWNER", "DAC_OVERRIDE"}
	}
	return value
}

func (d *Docker) attachGateway(ctx context.Context, network string) error {
	var gateway struct {
		ID     string
		Config struct{ Labels map[string]string }
		State  struct{ Running bool }
	}
	if err := d.json(ctx, "GET", "/containers/"+url.PathEscape(d.GatewayContainer)+"/json", nil, &gateway); err != nil {
		return Fail("WORKSPACE_GATEWAY_UNAVAILABLE")
	}
	if gateway.Config.Labels[namespaceLabel] != d.namespace || gateway.Config.Labels["rock.controlplane.role"] != "gateway" || !gateway.State.Running {
		return Fail("WORKSPACE_GATEWAY_UNAVAILABLE")
	}
	var current struct{ Containers map[string]any }
	if err := d.json(ctx, "GET", "/networks/"+network, nil, &current); err != nil {
		return err
	}
	if _, exists := current.Containers[gateway.ID]; exists {
		return nil
	}
	if err := d.json(ctx, "POST", "/networks/"+network+"/connect", map[string]any{"Container": gateway.ID}, nil); err != nil {
		return Fail("WORKSPACE_GATEWAY_UNAVAILABLE")
	}
	return nil
}

// ReconcileGateway restores attachments after the gateway container is recreated.
func (d *Docker) ReconcileGateway(ctx context.Context) error {
	if d.GatewayContainer == "" {
		return nil
	}
	filters, _ := json.Marshal(map[string][]string{"label": {namespaceLabel + "=" + d.namespace, workspaceLabel}})
	var networks []struct {
		ID     string
		Labels map[string]string
	}
	if err := d.json(ctx, "GET", "/networks?filters="+url.QueryEscape(string(filters)), nil, &networks); err != nil {
		return err
	}
	for _, network := range networks {
		if network.Labels[namespaceLabel] != d.namespace {
			continue
		}
		if id, err := uuid.Parse(network.Labels[workspaceLabel]); err != nil || id == uuid.Nil {
			continue
		}
		var detail struct{ Containers map[string]any }
		if err := d.json(ctx, "GET", "/networks/"+network.ID, nil, &detail); err != nil {
			if isDockerStatus(err, 404) {
				continue
			}
			return err
		}
		hasWorkspace := false
		for id := range detail.Containers {
			var container struct {
				Config struct{ Labels map[string]string }
			}
			if err := d.json(ctx, "GET", "/containers/"+id+"/json", nil, &container); err != nil {
				if isDockerStatus(err, 404) {
					continue
				}
				return err
			}
			if container.Config.Labels[namespaceLabel] == d.namespace && container.Config.Labels[workspaceLabel] == network.Labels[workspaceLabel] && container.Config.Labels["rock.controlplane.role"] != "prepare" {
				hasWorkspace = true
			}
		}
		if !hasWorkspace {
			continue
		}
		if err := d.attachGateway(ctx, network.ID); err != nil {
			return err
		}
	}
	return nil
}

const prepareRepository = `
git_safe() { git -c safe.directory="$PWD" -c core.hooksPath=/dev/null -c protocol.allow=never -c protocol.https.allow=always "$@"; }
if [ -f .git/rock-source-commit ]; then
  test "$(cat .git/rock-source-commit)" = "$ROCK_SOURCE_COMMIT"
  test "$(git_safe remote get-url origin)" = "$ROCK_REPOSITORY_URL"
else
  if [ ! -d .git ]; then
    test -z "$(ls -A .)"
    git_safe init .
    git_safe remote add origin "$ROCK_REPOSITORY_URL"
  fi
  test "$(git_safe remote get-url origin)" = "$ROCK_REPOSITORY_URL"
  git_safe fetch --no-tags origin "refs/heads/$ROCK_SOURCE_BRANCH"
  git_safe cat-file -e "$ROCK_SOURCE_COMMIT^{commit}"
  git_safe merge-base --is-ancestor "$ROCK_SOURCE_COMMIT" FETCH_HEAD
  if git_safe rev-parse --verify HEAD >/dev/null 2>&1; then
    test "$(git_safe rev-parse HEAD)" = "$ROCK_SOURCE_COMMIT"
    test "$(git_safe symbolic-ref --short HEAD)" = "$ROCK_WORK_BRANCH"
  else
    git_safe checkout -b "$ROCK_WORK_BRANCH" "$ROCK_SOURCE_COMMIT"
  fi
  printf '%s' "$ROCK_SOURCE_COMMIT" > .git/rock-source-commit
fi
`

const prepareCode = `
cd /workspace
` + prepareRepository + `
chown -R "$ROCK_RUN_USER" /workspace
`

func (d *Docker) removeHelper(ctx context.Context, name string, w workspace.Workspace) error {
	_, err := d.inspect(ctx, name, w)
	if isDockerStatus(err, 404) {
		return nil
	}
	if err != nil {
		return err
	}
	return d.json(ctx, "DELETE", "/containers/"+name+"?force=true", nil, nil)
}

func (d *Docker) prepare(ctx context.Context, in Input, volume, network string) error {
	if in.Workspace.RepositoryCredentialID != nil {
		return d.preparePrivateGit(ctx, in, volume, network)
	}
	attempt := in.AttemptID
	if attempt == uuid.Nil {
		attempt = uuid.New()
	}
	name := in.Workspace.Name + "-init-" + attempt.String()
	filters, _ := json.Marshal(map[string][]string{"label": {namespaceLabel + "=" + d.namespace, workspaceLabel + "=" + in.Workspace.ID.String(), "rock.controlplane.role=prepare"}})
	var previous []struct {
		ID     string
		Labels map[string]string
	}
	if err := d.json(ctx, "GET", "/containers/json?all=1&filters="+url.QueryEscape(string(filters)), nil, &previous); err != nil {
		return err
	}
	for _, container := range previous {
		if container.Labels["rock.controlplane.attempt"] != attempt.String() {
			if err := d.removeHelper(ctx, container.ID, in.Workspace); err != nil {
				return err
			}
		}
	}
	if err := d.removeHelper(ctx, name, in.Workspace); err != nil {
		return err
	}
	var created struct{ ID string }
	labels := d.labels(in.Workspace)
	labels["rock.controlplane.role"] = "prepare"
	labels["rock.controlplane.attempt"] = attempt.String()
	err := d.json(ctx, "POST", "/containers/create?name="+url.QueryEscape(name), map[string]any{
		"Image": in.Workspace.ImageReference, "User": "0:0", "WorkingDir": "/workspace", "Entrypoint": []string{"/bin/sh", "-eu", "-c"}, "Cmd": []string{prepareCode},
		"Env":    []string{"GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "HOME=/tmp", "ROCK_REPOSITORY_URL=" + in.RepositoryURL, "ROCK_SOURCE_BRANCH=" + in.Workspace.SourceBranch, "ROCK_SOURCE_COMMIT=" + in.Workspace.SourceCommit, "ROCK_WORK_BRANCH=" + in.Workspace.WorkBranch, "ROCK_RUN_USER=" + in.Configuration.RunUser},
		"Labels": labels, "HostConfig": d.hostConfig(volume, network, true),
	}, &created)
	if err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = d.removeHelper(cleanup, name, in.Workspace)
	}()
	if err = d.json(ctx, "POST", "/containers/"+created.ID+"/start", nil, nil); err != nil {
		return err
	}
	var exited struct{ StatusCode int }
	if err = d.json(ctx, "POST", "/containers/"+created.ID+"/wait?condition=not-running", nil, &exited); err != nil {
		return err
	}
	if exited.StatusCode != 0 {
		return Fail("WORKSPACE_CODE_PREPARATION_FAILED")
	}
	return nil
}

func (d *Docker) copyProbe(ctx context.Context, id string) error {
	var archive bytes.Buffer
	w := tar.NewWriter(&archive)
	if err := w.WriteHeader(&tar.Header{Name: "rock-runtime-probe", Mode: 0555, Size: int64(len(d.probe))}); err != nil {
		return err
	}
	if _, err := w.Write(d.probe); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	response, err := d.request(ctx, "PUT", "/containers/"+id+"/archive?path=/tmp", &archive, "application/x-tar")
	if err != nil {
		return err
	}
	response.Body.Close()
	return nil
}

func (d *Docker) probeOnce(ctx context.Context, id string, in Input) (bool, bool, error) {
	var created struct{ ID string }
	config := in.Configuration
	args := []string{"/tmp/rock-runtime-probe", "probe", "-ide-url", fmt.Sprintf("http://127.0.0.1:%d%s", config.IDEPort, config.HealthcheckPath), "-ssh-address", fmt.Sprintf("127.0.0.1:%d", config.SSHPort)}
	if err := d.json(ctx, "POST", "/containers/"+id+"/exec", map[string]any{"Cmd": args, "User": config.RunUser, "AttachStdout": false, "AttachStderr": false}, &created); err != nil {
		return false, false, err
	}
	if err := d.json(ctx, "POST", "/exec/"+created.ID+"/start", map[string]any{"Detach": true, "Tty": false}, nil); err != nil {
		return false, false, err
	}
	for {
		var state struct {
			Running  bool
			ExitCode int
		}
		if err := d.json(ctx, "GET", "/exec/"+created.ID+"/json", nil, &state); err != nil {
			return false, false, err
		}
		if !state.Running {
			if state.ExitCode < 0 || state.ExitCode > 3 {
				return false, false, Fail("WORKSPACE_PROBE_FAILED")
			}
			return state.ExitCode&1 == 0, state.ExitCode&2 == 0, nil
		}
		if err := delay(ctx, 100*time.Millisecond); err != nil {
			return false, false, err
		}
	}
}

func delay(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (d *Docker) Provision(ctx context.Context, in Input, observe func(workspace.Runtime) error) (value workspace.Runtime, err error) {
	if !d.ownsRuntime(in.Workspace.Runtime) {
		return in.Workspace.Runtime, Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	value = workspace.Runtime{Phase: "pulling_image", Backend: "docker", Namespace: d.namespace, VolumeName: "rock-ws-" + in.Workspace.ID.String()}
	if err = observe(value); err != nil {
		return
	}
	if err = d.environmentImage(ctx, in.Configuration, func(ctx context.Context) (RegistryCredential, error) {
		return d.RegistryCredentials.LoadWorkspace(ctx, in.Claim)
	}); err != nil {
		return
	}
	network := "rock-net-" + in.Workspace.ID.String()
	if err = d.ensureResources(ctx, in, value.VolumeName, network); err != nil {
		return
	}
	value.VolumeReady, value.Phase = true, "preparing_code"
	if err = observe(value); err != nil {
		return
	}
	if err = d.prepare(ctx, in, value.VolumeName, network); err != nil {
		return
	}
	value.CodeReady, value.Phase = true, "starting_environment"
	if err = observe(value); err != nil {
		return
	}
	state, inspectErr := d.inspect(ctx, in.Workspace.Name, in.Workspace)
	if isDockerStatus(inspectErr, 404) {
		body := map[string]any{"Image": in.Workspace.ImageReference, "User": in.Configuration.RunUser, "WorkingDir": "/workspace", "Labels": d.labels(in.Workspace), "HostConfig": d.hostConfig(value.VolumeName, network, false)}
		if in.Workspace.ModelBindingID != nil {
			body["HostConfig"].(map[string]any)["Tmpfs"] = modelTmpfs()
		}
		if len(in.Configuration.StartupCommand) > 0 {
			body["Entrypoint"] = in.Configuration.StartupCommand
			body["Cmd"] = []string{}
		}
		var created struct{ ID string }
		if err = d.json(ctx, "POST", "/containers/create?name="+url.QueryEscape(in.Workspace.Name), body, &created); err != nil {
			return
		}
		state, inspectErr = d.inspect(ctx, in.Workspace.Name, in.Workspace)
	}
	if inspectErr != nil {
		err = inspectErr
		return
	}
	found := false
	for _, mount := range state.Mounts {
		if mount.Type == "volume" && mount.Name == value.VolumeName && mount.Destination == "/workspace" {
			found = true
		}
	}
	if !found {
		err = Fail("WORKSPACE_RESOURCE_CONFLICT")
		return
	}
	value.InstanceID = state.ID
	defer func() {
		if err != nil && !errors.Is(err, ErrLeaseLost) && ctx.Err() == nil {
			stop, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_ = d.json(stop, "POST", "/containers/"+state.ID+"/stop?t=5", nil, nil)
		}
	}()
	if !state.State.Running {
		if err = d.json(ctx, "POST", "/containers/"+state.ID+"/start", nil, nil); err != nil {
			return
		}
	}
	if d.GatewayContainer != "" {
		if err = d.attachGateway(ctx, network); err != nil {
			return
		}
		value.GatewayNamespace = d.namespace
	}
	if err = d.copyProbe(ctx, state.ID); err != nil {
		err = Fail("WORKSPACE_PROBE_INSTALL_FAILED")
		return
	}
	d.configureModel(ctx, in, state.ID, &value)
	value, err = d.waitReady(ctx, in, state.ID, value, observe)
	return
}

// ProbeServices returns a bit mask: IDE failure=1, SSH failure=2.
func ProbeServices(ctx context.Context, ideURL, sshAddress string) int {
	result := 0
	client := &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, "GET", ideURL, nil)
	if err != nil {
		result |= 1
	} else {
		response, err := client.Do(req)
		if err != nil {
			result |= 1
		} else {
			response.Body.Close()
			if response.StatusCode < 200 || response.StatusCode >= 300 {
				result |= 1
			}
		}
	}
	conn, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", sshAddress)
	if err != nil {
		return result | 2
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	banner, err := bufio.NewReader(io.LimitReader(conn, 256)).ReadString('\n')
	if err != nil || !strings.HasPrefix(banner, "SSH-2.0-") {
		result |= 2
	}
	return result
}
