package workspaceruntime

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"io"
	"net/url"
	"rock/internal/controlplane/aimodel"
	"rock/internal/controlplane/workspace"
	"time"
)

type ModelCredentialSource interface {
	LoadModelCheck(context.Context, aimodel.Claim) (aimodel.Configuration, []byte, error)
	LoadModelWorkspace(context.Context, Claim) (aimodel.Configuration, []byte, error)
}
type modelRegistrySource interface {
	LoadModelImage(context.Context, aimodel.Claim) (RegistryCredential, error)
}

func modelTmpfs() map[string]string {
	return map[string]string{aimodel.RuntimeDirectory: "rw,noexec,nosuid,nodev,size=1m,mode=1777"}
}
func (d *Docker) installModel(ctx context.Context, container, user string, c aimodel.Configuration, secret []byte) error {
	data, err := json.Marshal(aimodel.RuntimeInput{Configuration: c, Secret: secret})
	if err != nil {
		return err
	}
	defer clear(data)
	command := []string{"/tmp/rock-runtime-probe", "model-install"}
	if err = d.deliverInput(ctx, container, user, command, data); err != nil {
		return err
	}
	const launcher = "#!/bin/sh\nexec /tmp/rock-runtime-probe model-run \"$@\"\n"
	var archive bytes.Buffer
	w := tar.NewWriter(&archive)
	if err = w.WriteHeader(&tar.Header{Name: "rock-ai", Mode: 0555, Size: int64(len(launcher))}); err != nil {
		return err
	}
	if _, err = w.Write([]byte(launcher)); err != nil {
		return err
	}
	if err = w.Close(); err != nil {
		return err
	}
	response, err := d.request(ctx, "PUT", "/containers/"+container+"/archive?path=/usr/local/bin", &archive, "application/x-tar")
	if err != nil {
		return err
	}
	response.Body.Close()
	return nil
}
func (d *Docker) configureModel(ctx context.Context, in Input, id string, value *workspace.Runtime) {
	value.ModelReady = false
	value.ModelErrorCode = ""
	if in.Workspace.ModelBindingID == nil {
		return
	}
	value.ModelErrorCode = "MODEL_CREDENTIAL_UNAVAILABLE"
	// Remove any previous delivery before rechecking the current authorization.
	if d.checkExec(ctx, id, in.Configuration.RunUser, []string{"/bin/sh", "-eu", "-c", "rm -f /run/rock-model/config /run/rock-model/config.next"}) != nil {
		return
	}
	if d.ModelCredentials == nil {
		return
	}
	c, secret, err := d.ModelCredentials.LoadModelWorkspace(ctx, in.Claim)
	if err != nil {
		return
	}
	defer clear(secret)
	if err = d.installModel(ctx, id, in.Configuration.RunUser, c, secret); err != nil {
		value.ModelErrorCode = "MODEL_CONFIGURATION_FAILED"
		return
	}
	value.ModelReady = true
	value.ModelErrorCode = ""
}
func (d *Docker) CleanupModel(ctx context.Context, id uuid.UUID) error {
	w := workspace.Workspace{ID: id}
	name := "rock-model-" + id.String()
	filters, _ := json.Marshal(map[string][]string{"label": {namespaceLabel + "=" + d.namespace, workspaceLabel + "=" + id.String(), "rock.controlplane.role=model-check"}})
	var containers []struct{ ID string }
	if err := d.json(ctx, "GET", "/containers/json?all=1&filters="+url.QueryEscape(string(filters)), nil, &containers); err != nil {
		return err
	}
	for _, c := range containers {
		var state containerState
		if err := d.json(ctx, "GET", "/containers/"+c.ID+"/json", nil, &state); err != nil {
			if isDockerStatus(err, 404) {
				continue
			}
			return err
		}
		if !d.owned(state.Config.Labels, w) || state.Config.Labels["rock.controlplane.role"] != "model-check" {
			return errors.New("model resource ownership mismatch")
		}
		if err := d.json(ctx, "DELETE", "/containers/"+c.ID+"?force=true", nil, nil); err != nil && !isDockerStatus(err, 404) {
			return err
		}
	}
	var network struct{ Labels map[string]string }
	err := d.json(ctx, "GET", "/networks/"+name, nil, &network)
	if isDockerStatus(err, 404) {
		return nil
	}
	if err != nil {
		return err
	}
	if !d.owned(network.Labels, w) || network.Labels["rock.controlplane.role"] != "model-check" {
		return errors.New("model network ownership mismatch")
	}
	return d.json(ctx, "DELETE", "/networks/"+name, nil, nil)
}
func (d *Docker) CheckModel(ctx context.Context, in aimodel.Input, observe func(string) error) (result aimodel.Result, err error) {
	fail := aimodel.Fail
	if err = d.CleanupModel(ctx, in.Check.ID); err != nil {
		return result, fail("MODEL_CHECK_CLEANUP_FAILED")
	}
	defer func() {
		clean, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		if d.CleanupModel(clean, in.Check.ID) != nil {
			err = fail("MODEL_CHECK_CLEANUP_FAILED")
		} else {
			result.CleanupReady = true
		}
	}()
	if d.ModelCredentials == nil {
		return result, fail("MODEL_CREDENTIAL_UNAVAILABLE")
	}
	if err = observe("pulling_image"); err != nil {
		return
	}
	if err = d.environmentImage(ctx, in.Version.Configuration, func(ctx context.Context) (RegistryCredential, error) {
		source, ok := d.RegistryCredentials.(modelRegistrySource)
		if !ok {
			return RegistryCredential{}, Fail("REGISTRY_CREDENTIAL_UNAVAILABLE")
		}
		return source.LoadModelImage(ctx, in.Claim)
	}); err != nil {
		return result, fail("MODEL_IMAGE_UNAVAILABLE")
	}
	if err = observe("starting_check"); err != nil {
		return
	}
	name := "rock-model-" + in.Check.ID.String()
	w := workspace.Workspace{ID: in.Check.ID}
	labels := d.labels(w)
	labels["rock.controlplane.role"] = "model-check"
	if err = d.json(ctx, "POST", "/networks/create", map[string]any{"Name": name, "Driver": "bridge", "Labels": labels}, nil); err != nil {
		return result, fail("MODEL_CHECK_START_FAILED")
	}
	host := map[string]any{"NetworkMode": name, "CapDrop": []string{"ALL"}, "SecurityOpt": []string{"no-new-privileges:true"}, "Memory": int64(2 << 30), "NanoCpus": int64(1_000_000_000), "PidsLimit": 128, "LogConfig": map[string]any{"Type": "none"}, "Tmpfs": modelTmpfs()}
	var created struct{ ID string }
	if err = d.json(ctx, "POST", "/containers/create?name="+name, map[string]any{"Image": in.Version.ImageReference, "User": in.Version.RunUser, "WorkingDir": "/tmp", "Entrypoint": []string{"/bin/sh", "-eu", "-c"}, "Cmd": []string{"while :; do sleep 60; done"}, "Labels": labels, "HostConfig": host}, &created); err != nil {
		return result, fail("MODEL_CHECK_START_FAILED")
	}
	if d.json(ctx, "POST", "/containers/"+created.ID+"/start", nil, nil) != nil || d.copyProbe(ctx, created.ID) != nil {
		return result, fail("MODEL_CHECK_START_FAILED")
	}
	c, secret, e := d.ModelCredentials.LoadModelCheck(ctx, in.Claim)
	if e != nil {
		return result, fail("MODEL_CREDENTIAL_UNAVAILABLE")
	}
	defer clear(secret)
	if err = d.installModel(ctx, created.ID, in.Version.RunUser, c, secret); err != nil {
		return result, fail("MODEL_CONFIGURATION_FAILED")
	}
	if err = observe("checking_protocol"); err != nil {
		return
	}
	if d.checkExec(ctx, created.ID, in.Version.RunUser, []string{"/tmp/rock-runtime-probe", "model-probe"}) != nil {
		return result, fail("MODEL_PROBE_EXECUTION_FAILED")
	}
	var reader struct{ ID string }
	if d.json(ctx, "POST", "/containers/"+created.ID+"/exec", map[string]any{"User": in.Version.RunUser, "Cmd": []string{"/bin/cat", aimodel.RuntimeDirectory + "/result.json"}, "AttachStdout": true, "AttachStderr": false}, &reader) != nil {
		return result, fail("MODEL_PROBE_RESULT_UNAVAILABLE")
	}
	response, e := d.request(ctx, "POST", "/exec/"+reader.ID+"/start", bytes.NewBufferString(`{"Detach":false,"Tty":false}`), "application/json")
	if e != nil {
		return result, fail("MODEL_PROBE_RESULT_UNAVAILABLE")
	}
	defer response.Body.Close()
	data, e := readModelOutput(response.Body)
	if e != nil {
		return result, fail("MODEL_PROBE_FAILED")
	}
	var outcome struct {
		Result    aimodel.Result `json:"result"`
		ErrorCode string         `json:"error_code"`
	}
	if json.Unmarshal(data, &outcome) != nil {
		return result, fail("MODEL_PROBE_RESULT_INVALID")
	}
	result = outcome.Result
	if outcome.ErrorCode != "" {
		return result, fail(outcome.ErrorCode)
	}
	return result, nil
}

func readModelOutput(reader io.Reader) ([]byte, error) {
	stream := io.LimitReader(reader, 16385)
	var output bytes.Buffer
	for {
		var header [8]byte
		_, err := io.ReadFull(stream, header[:])
		if errors.Is(err, io.EOF) {
			return output.Bytes(), nil
		}
		if err != nil || header[0] != 1 {
			return nil, errors.New("invalid model output frame")
		}
		length := binary.BigEndian.Uint32(header[4:])
		if length > 8192 || output.Len()+int(length) > 8192 {
			return nil, errors.New("model output too large")
		}
		if _, err = io.CopyN(&output, stream, int64(length)); err != nil {
			return nil, errors.New("incomplete model output")
		}
	}
}
