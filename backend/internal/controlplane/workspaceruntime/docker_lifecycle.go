package workspaceruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"time"

	"rock/internal/controlplane/workspace"
)

func (d *Docker) ChangeLifecycle(ctx context.Context, in Input, action workspace.Action, observe func(workspace.Runtime) error) (value workspace.Runtime, err error) {
	w := in.Workspace
	value = w.Runtime
	if !d.ownsRuntime(value) {
		return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	if value.Namespace == "" && value.GatewayNamespace != "" {
		value.Namespace = value.GatewayNamespace
	}
	value.Action = action
	value.Phase = string(action) + "_running"
	value.IDEReady = false
	value.SSHReady = false
	value.ModelReady = false
	if err = observe(value); err != nil {
		return
	}
	state, inspectErr := d.inspect(ctx, w.Name, w)
	if isDockerStatus(inspectErr, 404) {
		if action != workspace.ActionRecycle {
			return value, Fail("WORKSPACE_INSTANCE_MISSING")
		}
	} else {
		if inspectErr != nil {
			return value, inspectErr
		}
		if value.InstanceID != "" && state.ID != value.InstanceID {
			return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
		}
		volume := "rock-ws-" + w.ID.String()
		mounted := false
		for _, mount := range state.Mounts {
			if mount.Type == "volume" && mount.Name == volume && mount.Destination == "/workspace" {
				mounted = true
			}
		}
		if !mounted {
			return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
		}
		value.InstanceID = state.ID
		value.VolumeName = volume
		if action == workspace.ActionPause || action == workspace.ActionRecycle {
			if err = observe(value); err != nil {
				return
			}
			if state.State.Running {
				if err = d.json(ctx, "POST", "/containers/"+state.ID+"/stop?t=10", nil, nil); err != nil && !isDockerStatus(err, 304) {
					return
				}
			}
			if action == workspace.ActionRecycle {
				if err = observe(value); err != nil {
					return
				}
				if err = d.json(ctx, "DELETE", "/containers/"+state.ID, nil, nil); err != nil && !isDockerStatus(err, 404) {
					return
				}
			}
		}
		if action == workspace.ActionResume {
			var stored struct{ Labels map[string]string }
			if err = d.json(ctx, "GET", "/volumes/"+volume, nil, &stored); err != nil {
				return value, Fail("WORKSPACE_VOLUME_MISSING")
			}
			if !d.owned(stored.Labels, w) {
				return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
			}
			value.VolumeReady = true
			if !state.State.Running {
				if err = d.json(ctx, "POST", "/containers/"+state.ID+"/start", nil, nil); err != nil {
					return
				}
			}
			defer func() {
				if err != nil && !errors.Is(err, ErrLeaseLost) && ctx.Err() == nil {
					stop, cancel := context.WithTimeout(context.Background(), 15*time.Second)
					defer cancel()
					_ = d.json(stop, "POST", "/containers/"+state.ID+"/stop?t=5", nil, nil)
				}
			}()
			if d.GatewayContainer != "" {
				if err = d.attachGateway(ctx, "rock-net-"+w.ID.String()); err != nil {
					return
				}
				value.GatewayNamespace = d.namespace
			}
			if err = d.copyProbe(ctx, state.ID); err != nil {
				return value, Fail("WORKSPACE_PROBE_INSTALL_FAILED")
			}
			d.configureModel(ctx, in, state.ID, &value)
			return d.waitReady(ctx, in, state.ID, value, observe)
		}
	}
	if action == workspace.ActionRecycle {
		filters, _ := json.Marshal(map[string][]string{"label": {namespaceLabel + "=" + d.namespace, workspaceLabel + "=" + w.ID.String(), "rock.controlplane.role=prepare"}})
		var helpers []struct{ ID string }
		if err = d.json(ctx, "GET", "/containers/json?all=1&filters="+url.QueryEscape(string(filters)), nil, &helpers); err != nil {
			return
		}
		for _, helper := range helpers {
			if err = observe(value); err != nil {
				return
			}
			if err = d.removeHelper(ctx, helper.ID, w); err != nil {
				return
			}
		}
		if err = observe(value); err != nil {
			return
		}
		if err = d.recycleNetwork(ctx, w); err != nil {
			return
		}
		value.InstanceID = ""
		value.GatewayNamespace = ""
	}
	value.Phase = string(action.CompletedStatus())
	return value, nil
}

func (d *Docker) recycleNetwork(ctx context.Context, w workspace.Workspace) error {
	name := "rock-net-" + w.ID.String()
	var network struct {
		Labels     map[string]string
		Containers map[string]any
	}
	err := d.json(ctx, "GET", "/networks/"+name, nil, &network)
	if isDockerStatus(err, 404) {
		return nil
	}
	if err != nil {
		return err
	}
	if !d.owned(network.Labels, w) {
		return Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	for id := range network.Containers {
		var container struct {
			Config struct{ Labels map[string]string }
		}
		if err := d.json(ctx, "GET", "/containers/"+id+"/json", nil, &container); err != nil {
			return err
		}
		if container.Config.Labels[namespaceLabel] != d.namespace || container.Config.Labels["rock.controlplane.role"] != "gateway" {
			return Fail("WORKSPACE_RESOURCE_CONFLICT")
		}
		if err := d.json(ctx, "POST", "/networks/"+name+"/disconnect", map[string]any{"Container": id, "Force": true}, nil); err != nil {
			return err
		}
	}
	err = d.json(ctx, "DELETE", "/networks/"+name, nil, nil)
	if isDockerStatus(err, 404) {
		return nil
	}
	return err
}

func (d *Docker) waitReady(ctx context.Context, in Input, container string, value workspace.Runtime, observe func(workspace.Runtime) error) (workspace.Runtime, error) {
	value.Phase = "checking_services"
	ready, cancel := context.WithTimeout(ctx, d.ReadyTimeout)
	defer cancel()
	for {
		var err error
		value.IDEReady, value.SSHReady, err = d.probeOnce(ready, container, in)
		if err != nil {
			if ctx.Err() == nil && ready.Err() != nil {
				err = Fail("WORKSPACE_READINESS_TIMEOUT")
			}
			return value, err
		}
		if err = observe(value); err != nil {
			return value, err
		}
		if value.IDEReady && value.SSHReady {
			value.Phase = "ready"
			return value, nil
		}
		if err = delay(ready, 2*time.Second); err != nil {
			if ctx.Err() == nil {
				err = Fail("WORKSPACE_READINESS_TIMEOUT")
			}
			return value, err
		}
	}
}
