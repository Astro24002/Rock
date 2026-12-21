package workspaceruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"time"

	"rock/internal/controlplane/environmentcheck"
	"rock/internal/controlplane/workspace"
)

func (d *Docker) CheckEnvironment(ctx context.Context, in environmentcheck.Input, observe func(string, environmentcheck.Result) error) (result environmentcheck.Result, err error) {
	w := workspace.Workspace{ID: in.Check.ID, Name: "rock-check-" + in.Check.ID.String(), ImageReference: in.Version.ImageReference}
	volume := "rock-check-" + in.Check.ID.String()
	cfg := in.Version.Configuration
	fail := func(code string) error { return environmentcheck.Fail(code) }
	if cfg.Normalize() != nil || in.Check.ImageReference != cfg.ImageReference {
		return result, fail("ENVIRONMENT_CONFIGURATION_INVALID")
	}
	if err = d.cleanupEnvironmentCheck(ctx, w, volume); err != nil {
		return result, fail("ENVIRONMENT_CHECK_CLEANUP_FAILED")
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		if cleanupErr := d.cleanupEnvironmentCheck(cleanup, w, volume); cleanupErr != nil {
			err = fail("ENVIRONMENT_CHECK_CLEANUP_FAILED")
		} else {
			result.CleanupReady = true
		}
	}()
	step := func(phase string) error { return observe(phase, result) }
	if err = step("pulling_image"); err != nil {
		return
	}
	if err = d.environmentImage(ctx, cfg, func(ctx context.Context) (RegistryCredential, error) {
		return d.RegistryCredentials.LoadCheck(ctx, in.Claim)
	}); err != nil {
		var failure *Failure
		if errors.As(err, &failure) && failure.Code == "REGISTRY_CREDENTIAL_UNAVAILABLE" {
			return result, fail(failure.Code)
		}
		return result, fail("ENVIRONMENT_IMAGE_UNAVAILABLE")
	}
	result.ImageReady = true
	if err = step("checking_tools"); err != nil {
		return
	}
	labels := d.labels(w)
	labels["rock.controlplane.role"] = "environment-check"
	if err = d.json(ctx, "POST", "/volumes/create", map[string]any{"Name": volume, "Labels": labels}, nil); err != nil {
		return result, fail("ENVIRONMENT_CHECK_PREPARATION_FAILED")
	}
	var stored struct{ Labels map[string]string }
	if err = d.json(ctx, "GET", "/volumes/"+volume, nil, &stored); err != nil || !d.owned(stored.Labels, w) {
		return result, fail("ENVIRONMENT_CHECK_RESOURCE_CONFLICT")
	}
	host := d.hostConfig(volume, "none", true)
	host["LogConfig"] = map[string]any{"Type": "none"}
	// Only an empty, disposable volume is initialized; no repository or credential is supplied.
	const prepare = `command -v git >/dev/null; command -v chown >/dev/null; test -s /etc/ssl/certs/ca-certificates.crt; git -c core.hooksPath=/dev/null init -q /workspace; chown -R "$ROCK_RUN_USER" /workspace`
	var created struct{ ID string }
	if err = d.json(ctx, "POST", "/containers/create?name="+url.QueryEscape(w.Name+"-prepare"), map[string]any{"Image": cfg.ImageReference, "User": "0:0", "WorkingDir": "/workspace", "Entrypoint": []string{"/bin/sh", "-eu", "-c"}, "Cmd": []string{prepare}, "Env": []string{"ROCK_RUN_USER=" + cfg.RunUser, "HOME=/tmp"}, "Labels": labels, "HostConfig": host}, &created); err != nil {
		return result, fail("ENVIRONMENT_TOOLS_INVALID")
	}
	if err = d.json(ctx, "POST", "/containers/"+created.ID+"/start", nil, nil); err != nil {
		return result, fail("ENVIRONMENT_TOOLS_INVALID")
	}
	var exited struct{ StatusCode int }
	if err = d.json(ctx, "POST", "/containers/"+created.ID+"/wait?condition=not-running", nil, &exited); err != nil || exited.StatusCode != 0 {
		return result, fail("ENVIRONMENT_TOOLS_INVALID")
	}
	result.ToolsReady = true
	host = d.hostConfig(volume, "none", false)
	host["LogConfig"] = map[string]any{"Type": "none"}
	payload := map[string]any{"Image": cfg.ImageReference, "User": cfg.RunUser, "WorkingDir": "/workspace", "Labels": labels, "HostConfig": host}
	if len(cfg.StartupCommand) > 0 {
		payload["Entrypoint"] = cfg.StartupCommand
		payload["Cmd"] = []string{}
	}
	if err = d.json(ctx, "POST", "/containers/create?name="+url.QueryEscape(w.Name), payload, &created); err != nil {
		return result, fail("ENVIRONMENT_START_FAILED")
	}
	if err = step("starting_environment"); err != nil {
		return
	}
	if err = d.json(ctx, "POST", "/containers/"+created.ID+"/start", nil, nil); err != nil {
		return result, fail("ENVIRONMENT_START_FAILED")
	}
	if err = d.copyProbe(ctx, created.ID); err != nil {
		return result, fail("ENVIRONMENT_PROBE_FAILED")
	}
	ready, stop := context.WithTimeout(ctx, d.ReadyTimeout)
	defer stop()
	if err = step("checking_services"); err != nil {
		return
	}
	for {
		result.IDEReady, result.SSHReady, err = d.probeOnce(ready, created.ID, Input{Configuration: cfg})
		if err != nil {
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			return result, fail("ENVIRONMENT_SERVICES_UNHEALTHY")
		}
		if err = step("checking_services"); err != nil {
			return
		}
		if result.IDEReady && result.SSHReady {
			break
		}
		if err = delay(ready, time.Second); err != nil {
			return result, fail("ENVIRONMENT_SERVICES_UNHEALTHY")
		}
	}
	if err = step("checking_contract"); err != nil {
		return
	}
	if err = d.checkExec(ctx, created.ID, cfg.RunUser, []string{"/bin/sh", "-eu", "-c", `test -w /workspace; test -d /workspace/.git; : > /workspace/.rock-contract-check; rm /workspace/.rock-contract-check; git --version >/dev/null`}); err != nil {
		return result, fail("ENVIRONMENT_WORKSPACE_NOT_WRITABLE")
	}
	result.SSHUserReady = cfg.SSHUser == ""
	if cfg.SSHUser != "" {
		if err = d.checkExec(ctx, created.ID, cfg.RunUser, []string{"id", "-u", cfg.SSHUser}); err != nil {
			return result, fail("ENVIRONMENT_SSH_USER_INVALID")
		}
		result.SSHUserReady = true
	}
	for _, tool := range cfg.AITools {
		binary := "codex"
		if tool == "claude_code" {
			binary = "claude"
		}
		if err = d.checkExec(ctx, created.ID, cfg.RunUser, []string{"/bin/sh", "-eu", "-c", "command -v " + binary + " >/dev/null"}); err != nil {
			return result, fail("ENVIRONMENT_AI_TOOL_MISSING")
		}
	}
	result.AIToolsReady = true
	if err = step("cleaning_up"); err != nil {
		return
	}
	return result, nil
}

func (d *Docker) checkExec(ctx context.Context, id, user string, args []string) error {
	var created struct{ ID string }
	if err := d.json(ctx, "POST", "/containers/"+id+"/exec", map[string]any{"User": user, "Cmd": args, "AttachStdout": false, "AttachStderr": false}, &created); err != nil {
		return err
	}
	if err := d.json(ctx, "POST", "/exec/"+created.ID+"/start", map[string]any{"Detach": true}, nil); err != nil {
		return err
	}
	for {
		var state struct {
			Running  bool
			ExitCode int
		}
		if err := d.json(ctx, "GET", "/exec/"+created.ID+"/json", nil, &state); err != nil {
			return err
		}
		if !state.Running {
			if state.ExitCode != 0 {
				return errors.New("environment command failed")
			}
			return nil
		}
		if err := delay(ctx, 100*time.Millisecond); err != nil {
			return err
		}
	}
}

func (d *Docker) cleanupEnvironmentCheck(ctx context.Context, w workspace.Workspace, volume string) error {
	filters, _ := json.Marshal(map[string][]string{"label": {namespaceLabel + "=" + d.namespace, workspaceLabel + "=" + w.ID.String(), "rock.controlplane.role=environment-check"}})
	var values []struct{ ID string }
	if err := d.json(ctx, "GET", "/containers/json?all=1&filters="+url.QueryEscape(string(filters)), nil, &values); err != nil {
		return err
	}
	for _, value := range values {
		state, err := d.inspect(ctx, value.ID, w)
		if err != nil {
			return err
		}
		if state.Config.Labels["rock.controlplane.role"] != "environment-check" {
			return errors.New("environment check ownership mismatch")
		}
		if err := d.json(ctx, "DELETE", "/containers/"+state.ID+"?force=1&v=1", nil, nil); err != nil && !isDockerStatus(err, 404) {
			return err
		}
	}
	var stored struct{ Labels map[string]string }
	err := d.json(ctx, "GET", "/volumes/"+volume, nil, &stored)
	if isDockerStatus(err, 404) {
		return nil
	}
	if err != nil {
		return err
	}
	if !d.owned(stored.Labels, w) || stored.Labels["rock.controlplane.role"] != "environment-check" {
		return errors.New("environment check volume ownership mismatch")
	}
	return d.json(ctx, "DELETE", "/volumes/"+volume, nil, nil)
}

func (d *Docker) CleanupEnvironment(ctx context.Context, in environmentcheck.Input) error {
	w := workspace.Workspace{ID: in.Check.ID, Name: "rock-check-" + in.Check.ID.String(), ImageReference: in.Check.ImageReference}
	return d.cleanupEnvironmentCheck(ctx, w, "rock-check-"+in.Check.ID.String())
}
