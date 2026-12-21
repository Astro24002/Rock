package workspaceruntime

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/sshkey"
	"rock/internal/controlplane/workspace"
)

type SSHSyncStore interface {
	ListReadyWorkspaces(context.Context) ([]workspace.Workspace, error)
	FindWorkspace(context.Context, uuid.UUID) (workspace.Workspace, error)
	FindDevelopmentEnvironmentVersion(context.Context, uuid.UUID) (devenvironment.Version, error)
	WorkspaceSSHKeys(context.Context, workspace.Workspace) ([]sshkey.Key, error)
	SaveWorkspaceSSH(context.Context, workspace.Workspace, workspace.Runtime) error
	WithWorkspaceExecutionLock(context.Context, uuid.UUID, func() error) error
}

func (d *Docker) ReconcileSSH(ctx context.Context, store SSHSyncStore) error {
	return reconcileSSH(ctx, store, func(w workspace.Workspace) bool {
		return d.ownsRuntime(w.Runtime) && w.Runtime.GatewayNamespace == d.namespace
	}, d.SyncSSH)
}

func reconcileSSH(ctx context.Context, store SSHSyncStore, owns func(workspace.Workspace) bool, sync func(context.Context, Input, []sshkey.Key) (workspace.Runtime, error)) error {
	values, err := store.ListReadyWorkspaces(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, value := range values {
		if !owns(value) || value.EnvironmentVersionID == nil {
			continue
		}
		err = store.WithWorkspaceExecutionLock(ctx, value.ID, func() error {
			w, err := store.FindWorkspace(ctx, value.ID)
			if err != nil {
				return err
			}
			if w.Status != workspace.StatusReady || !owns(w) || w.EnvironmentVersionID == nil {
				return nil
			}
			version, err := store.FindDevelopmentEnvironmentVersion(ctx, *w.EnvironmentVersionID)
			if err != nil {
				return err
			}
			if version.SSHUser == "" {
				return nil
			}
			keys, err := store.WorkspaceSSHKeys(ctx, w)
			if err != nil {
				return err
			}
			fingerprints := make([]string, 0, len(keys))
			for _, key := range keys {
				fingerprints = append(fingerprints, key.Fingerprint)
			}
			if w.Runtime.Backend != "kubernetes" && w.Runtime.SSHHostKey != "" && slices.Equal(fingerprints, w.Runtime.SSHKeyFingerprints) {
				return nil
			}
			result, err := sync(ctx, Input{Workspace: w, Configuration: version.Configuration}, keys)
			if err != nil {
				return err
			}
			if result.SSHHostKey == w.Runtime.SSHHostKey && slices.Equal(result.SSHKeyFingerprints, w.Runtime.SSHKeyFingerprints) {
				return nil
			}
			return store.SaveWorkspaceSSH(ctx, w, result)
		})
		if err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (d *Docker) SyncSSH(ctx context.Context, in Input, keys []sshkey.Key) (workspace.Runtime, error) {
	w, value := in.Workspace, in.Workspace.Runtime
	if !d.ownsRuntime(value) {
		return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	state, err := d.inspect(ctx, w.Name, w)
	if err != nil {
		return value, err
	}
	if state.ID != value.InstanceID || !state.State.Running {
		return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	contents, fingerprints, err := authorizedSSHKeys(keys)
	if err != nil {
		return value, err
	}
	var archive bytes.Buffer
	writer := tar.NewWriter(&archive)
	data := []byte(contents)
	if err = writer.WriteHeader(&tar.Header{Name: "rock-ssh-authorized-keys", Mode: 0444, Size: int64(len(data))}); err != nil {
		return value, err
	}
	if _, err = writer.Write(data); err != nil {
		return value, err
	}
	if err = writer.Close(); err != nil {
		return value, err
	}
	response, err := d.request(ctx, "PUT", "/containers/"+state.ID+"/archive?path=/tmp", &archive, "application/x-tar")
	if err != nil {
		return value, err
	}
	response.Body.Close()
	const script = `set -eu; umask 077; dir=/workspace/.git/rock-environment/ssh; mkdir -p "$dir"; cat /tmp/rock-ssh-authorized-keys > "$dir/authorized_keys.new"; chmod 0600 "$dir/authorized_keys.new"; mv -f "$dir/authorized_keys.new" "$dir/authorized_keys"`
	var created struct{ ID string }
	if err = d.json(ctx, "POST", "/containers/"+state.ID+"/exec", map[string]any{"User": in.Configuration.RunUser, "Cmd": []string{"/bin/sh", "-c", script}}, &created); err != nil {
		return value, err
	}
	if err = d.json(ctx, "POST", "/exec/"+created.ID+"/start", map[string]any{"Detach": true}, nil); err != nil {
		return value, err
	}
	for {
		var execution struct {
			Running  bool
			ExitCode int
		}
		if err = d.json(ctx, "GET", "/exec/"+created.ID+"/json", nil, &execution); err != nil {
			return value, err
		}
		if !execution.Running {
			if execution.ExitCode != 0 {
				return value, Fail("WORKSPACE_SSH_KEY_SYNC_FAILED")
			}
			break
		}
		if err = delay(ctx, 100*time.Millisecond); err != nil {
			return value, err
		}
	}
	response, err = d.request(ctx, "GET", "/containers/"+state.ID+"/archive?path="+url.QueryEscape("/workspace/.git/rock-environment/ssh/host_key.pub"), nil, "")
	if err != nil {
		return value, err
	}
	defer response.Body.Close()
	reader := tar.NewReader(io.LimitReader(response.Body, 32768))
	header, err := reader.Next()
	if err != nil || header.Size > 16384 || header.Typeflag != tar.TypeReg {
		return value, Fail("WORKSPACE_SSH_HOST_KEY_INVALID")
	}
	public, err := io.ReadAll(io.LimitReader(reader, 16385))
	if err != nil {
		return value, err
	}
	normalized, _, err := sshkey.Normalize(string(public))
	if err != nil {
		return value, Fail("WORKSPACE_SSH_HOST_KEY_INVALID")
	}
	value.SSHHostKey = normalized
	value.SSHKeyFingerprints = fingerprints
	return value, nil
}

func authorizedSSHKeys(keys []sshkey.Key) (string, []string, error) {
	var contents strings.Builder
	fingerprints := make([]string, 0, len(keys))
	for _, key := range keys {
		normalized, fingerprint, err := sshkey.Normalize(key.PublicKey)
		if err != nil || fingerprint != key.Fingerprint {
			return "", nil, Fail("WORKSPACE_SSH_KEY_INVALID")
		}
		contents.WriteString("restrict,pty " + normalized + "\n")
		fingerprints = append(fingerprints, fingerprint)
	}
	return contents.String(), fingerprints, nil
}
