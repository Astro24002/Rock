package workspaceruntime

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type GitCredential struct {
	Username string `json:"-"`
	Secret   []byte `json:"-"`
}
type GitCredentialSource interface {
	Load(context.Context, Claim) (GitCredential, error)
}

const privateGitPreparation = `
count=0
while [ ! -f /run/rock-git/ready ]; do
  count=$((count + 1)); test "$count" -lt 600; sleep 0.5
done
git_safe() { git -c core.hooksPath=/dev/null -c init.templateDir= -c protocol.allow=never -c protocol.https.allow=always -c http.followRedirects=false -c http.sslVerify=true -c credential.helper= -c fetch.recurseSubmodules=false "$@"; }
if [ -f /workspace/.git/rock-source-commit ]; then
  rm -f /run/rock-git/config
  export GIT_CONFIG_GLOBAL=/dev/null
  cd /workspace
  test "$(cat .git/rock-source-commit)" = "$ROCK_SOURCE_COMMIT"
  test "$(git_safe -c safe.directory=/workspace remote get-url origin)" = "$ROCK_REPOSITORY_URL"
else
  test -z "$(ls -A /workspace)"
  mkdir /tmp/repository
  cd /tmp/repository
  git_safe init .
  git_safe remote add origin "$ROCK_REPOSITORY_URL"
  git_safe fetch --no-tags origin "refs/heads/$ROCK_SOURCE_BRANCH"
  git_safe cat-file -e "$ROCK_SOURCE_COMMIT^{commit}"
  git_safe merge-base --is-ancestor "$ROCK_SOURCE_COMMIT" FETCH_HEAD
  rm -f /run/rock-git/config
  export GIT_CONFIG_GLOBAL=/dev/null
  git_safe checkout -b "$ROCK_WORK_BRANCH" "$ROCK_SOURCE_COMMIT"
  cp -a . /workspace/
  printf '%s' "$ROCK_SOURCE_COMMIT" > /workspace/.git/rock-source-commit
fi
chown -R "$ROCK_RUN_USER" /workspace
`

func (d *Docker) removeGitHelper(ctx context.Context, id string, in Input) error {
	var c containerState
	err := d.json(ctx, "GET", "/containers/"+url.PathEscape(id)+"/json", nil, &c)
	if isDockerStatus(err, 404) {
		return nil
	}
	if err != nil {
		return err
	}
	if !d.owned(c.Config.Labels, in.Workspace) || c.Config.Labels["rock.controlplane.role"] != "prepare" || c.Config.Labels["rock.controlplane.git-preparation"] != "true" || c.Config.Image != c.Config.Labels["rock.controlplane.helper-image"] {
		return Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	return d.json(ctx, "DELETE", "/containers/"+url.PathEscape(id)+"?force=true&v=true", nil, nil)
}

func (d *Docker) preparePrivateGit(ctx context.Context, in Input, volume, network string) error {
	if d.GitHelperImage == "" || d.GitCredentials == nil {
		return Fail("WORKSPACE_GIT_HELPER_UNAVAILABLE")
	}
	if in.Claim.WorkspaceID != in.Workspace.ID || in.Claim.Token != in.AttemptID {
		return ErrLeaseLost
	}
	if err := d.image(ctx, d.GitHelperImage); err != nil {
		return Fail("WORKSPACE_GIT_HELPER_UNAVAILABLE")
	}
	var image struct{ ID string }
	if err := d.json(ctx, "GET", "/images/"+url.PathEscape(d.GitHelperImage)+"/json", nil, &image); err != nil {
		return err
	}
	if !regexp.MustCompile(`^sha256:[0-9a-f]{64}$`).MatchString(image.ID) {
		return Fail("WORKSPACE_GIT_HELPER_UNAVAILABLE")
	}
	filters, _ := json.Marshal(map[string][]string{"label": {namespaceLabel + "=" + d.namespace, workspaceLabel + "=" + in.Workspace.ID.String(), "rock.controlplane.git-preparation=true"}})
	var previous []struct{ ID string }
	if err := d.json(ctx, "GET", "/containers/json?all=1&filters="+url.QueryEscape(string(filters)), nil, &previous); err != nil {
		return err
	}
	for _, old := range previous {
		if err := d.removeGitHelper(ctx, old.ID, in); err != nil {
			return err
		}
	}
	name := in.Workspace.Name + "-git-" + in.AttemptID.String()
	labels := d.labels(in.Workspace)
	labels["rock.controlplane.role"], labels["rock.controlplane.git-preparation"], labels["rock.controlplane.helper-image"] = "prepare", "true", image.ID
	labels["rock.controlplane.attempt"] = in.AttemptID.String()
	host := d.hostConfig(volume, network, true)
	host["ReadonlyRootfs"] = true
	host["Tmpfs"] = map[string]string{"/run/rock-git": "rw,noexec,nosuid,nodev,mode=0700,size=64k", "/tmp": "rw,noexec,nosuid,nodev,mode=1777,size=1g"}
	host["LogConfig"] = map[string]any{"Type": "none"}
	var created struct{ ID string }
	err := d.json(ctx, "POST", "/containers/create?name="+url.QueryEscape(name), map[string]any{
		"Image": image.ID, "User": "0:0", "WorkingDir": "/", "Entrypoint": []string{"/bin/sh", "-eu", "-c"}, "Cmd": []string{privateGitPreparation}, "Labels": labels, "HostConfig": host,
		"Env": []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/run/rock-git/config", "GIT_TERMINAL_PROMPT=0", "HOME=/run/rock-git", "ROCK_REPOSITORY_URL=" + in.RepositoryURL, "ROCK_SOURCE_BRANCH=" + in.Workspace.SourceBranch, "ROCK_SOURCE_COMMIT=" + in.Workspace.SourceCommit, "ROCK_WORK_BRANCH=" + in.Workspace.WorkBranch, "ROCK_RUN_USER=" + in.Configuration.RunUser},
	}, &created)
	if err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = d.removeGitHelper(cleanup, created.ID, in)
	}()
	if err = d.json(ctx, "POST", "/containers/"+created.ID+"/start", nil, nil); err != nil {
		return err
	}
	secret, err := d.GitCredentials.Load(ctx, in.Claim)
	if err != nil {
		return err
	}
	defer clear(secret.Secret)
	if secret.Username == "" || len(secret.Secret) == 0 {
		return Fail("WORKSPACE_GIT_CREDENTIAL_UNAVAILABLE")
	}
	// Only a tmpfs file receives the header. Docker config, argv, logs and code volumes do not.
	header := base64.StdEncoding.EncodeToString(append(append([]byte(secret.Username), ':'), secret.Secret...))
	config := []byte("[http \"" + strings.ReplaceAll(strings.ReplaceAll(in.RepositoryURL, `\`, `\\`), `"`, `\"`) + "\"]\n\textraHeader = Authorization: Basic " + header + "\n")
	defer clear(config)
	if err = d.deliverGitConfig(ctx, created.ID, config); err != nil {
		return err
	}
	var exited struct{ StatusCode int }
	if err = d.json(ctx, "POST", "/containers/"+created.ID+"/wait?condition=not-running", nil, &exited); err != nil {
		return err
	}
	if exited.StatusCode != 0 {
		return Fail("WORKSPACE_CODE_PREPARATION_FAILED")
	}
	if err = d.removeGitHelper(ctx, created.ID, in); err != nil {
		return Fail("WORKSPACE_GIT_HELPER_CLEANUP_FAILED")
	}
	return nil
}

func (d *Docker) deliverGitConfig(ctx context.Context, container string, config []byte) error {
	command := []string{"/bin/sh", "-eu", "-c", `umask 077; head -c "$1" > /run/rock-git/config; test "$(wc -c < /run/rock-git/config)" -eq "$1"; : > /run/rock-git/ready`, "rock-git-config", strconv.Itoa(len(config))}
	return d.deliverInput(ctx, container, "0:0", command, config)
}
func (d *Docker) deliverInput(ctx context.Context, container, user string, command []string, config []byte) error {
	var created struct{ ID string }
	if err := d.json(ctx, "POST", "/containers/"+container+"/exec", map[string]any{"Cmd": command, "User": user, "AttachStdin": true, "AttachStdout": false, "AttachStderr": false}, &created); err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, "POST", "http://docker/v1.45/exec/"+created.ID+"/start", strings.NewReader(`{"Detach":false,"Tty":false}`))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Connection", "Upgrade")
	request.Header.Set("Upgrade", "tcp")
	response, err := d.client.Do(request)
	if err != nil {
		return Fail("WORKSPACE_GIT_SECRET_DELIVERY_FAILED")
	}
	defer response.Body.Close()
	stream, ok := response.Body.(io.ReadWriteCloser)
	if response.StatusCode != http.StatusSwitchingProtocols || !ok {
		return Fail("WORKSPACE_GIT_SECRET_DELIVERY_FAILED")
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = stream.Close()
		case <-done:
		}
	}()
	if _, err = io.Copy(stream, bytes.NewReader(config)); err != nil {
		return Fail("WORKSPACE_GIT_SECRET_DELIVERY_FAILED")
	}
	// With no attached output, the Engine waits for stdin EOF before closing its stream.
	if closer, ok := stream.(interface{ CloseWrite() error }); ok {
		if err := closer.CloseWrite(); err != nil {
			return Fail("WORKSPACE_GIT_SECRET_DELIVERY_FAILED")
		}
	} else {
		return Fail("WORKSPACE_GIT_SECRET_DELIVERY_FAILED")
	}
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		var exited struct {
			Running  bool
			ExitCode int
		}
		if err = d.json(check, "GET", "/exec/"+created.ID+"/json", nil, &exited); err != nil {
			return err
		}
		if !exited.Running {
			if exited.ExitCode != 0 {
				return Fail("WORKSPACE_GIT_SECRET_DELIVERY_FAILED")
			}
			return nil
		}
		select {
		case <-check.Done():
			return Fail("WORKSPACE_GIT_SECRET_DELIVERY_FAILED")
		case <-ticker.C:
		}
	}
}
