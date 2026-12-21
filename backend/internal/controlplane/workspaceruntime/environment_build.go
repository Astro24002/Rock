package workspaceruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/environmentbuild"
)

const buildLabel = "rock.controlplane.environment-build"

func ValidRegistryPrefix(value string) bool {
	return environmentbuild.ValidRegistryPrefix(value)
}

func (d *Docker) BuildEnvironment(ctx context.Context, in environmentbuild.Input, observe func(string) error) (image string, err error) {
	fail := environmentbuild.Fail
	name := "rock-build-" + in.Build.ID.String()
	repo := d.RegistryPrefix + "/" + d.namespace + "/" + in.Build.EnvironmentID.String()
	tag := "build-" + in.Build.ID.String()
	labels := map[string]string{namespaceLabel: d.namespace, buildLabel: in.Build.ID.String(), "rock.controlplane.role": "environment-build"}
	if err = d.cleanupEnvironmentBuild(ctx, name, labels); err != nil {
		return "", fail("ENVIRONMENT_BUILD_RESOURCE_CONFLICT")
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 25*time.Second)
		defer stop()
		if d.cleanupEnvironmentBuild(cleanup, name, labels) != nil {
			image = ""
			err = fail("ENVIRONMENT_BUILD_CLEANUP_FAILED")
		}
	}()
	if !ValidRegistryPrefix(d.RegistryPrefix) {
		return "", fail("ENVIRONMENT_BUILD_REGISTRY_NOT_CONFIGURED")
	}
	if (in.Build.RegistryPrefix != "" && in.Build.RegistryPrefix != d.RegistryPrefix) || (in.Build.PublishCredentialID != nil && in.Build.RegistryPrefix == "") {
		return "", fail("ENVIRONMENT_BUILD_REGISTRY_CHANGED")
	}
	if in.Source.Validate() != nil || !environmentbuild.ValidScript(in.Build.Script) {
		return "", fail("ENVIRONMENT_BUILD_INPUT_INVALID")
	}
	// Revalidate a private source before recovering a cached build output too.
	if in.Source.RegistryCredentialID != nil {
		if err = observe("pulling_image"); err != nil {
			return "", err
		}
		if err = d.environmentImage(ctx, in.Source.Configuration, func(ctx context.Context) (RegistryCredential, error) {
			return d.RegistryCredentials.LoadBuild(ctx, in.Claim)
		}); err != nil {
			var failure *Failure
			if errors.As(err, &failure) && failure.Code == "REGISTRY_CREDENTIAL_UNAVAILABLE" {
				return "", fail(failure.Code)
			}
			return "", fail("ENVIRONMENT_BUILD_IMAGE_UNAVAILABLE")
		}
	}
	var candidate struct{ Config map[string]any }
	err = d.json(ctx, "GET", "/images/"+url.PathEscape(repo+":"+tag)+"/json", nil, &candidate)
	if err == nil {
		stored, _ := candidate.Config["Labels"].(map[string]any)
		if stored[namespaceLabel] != d.namespace || stored[buildLabel] != in.Build.ID.String() {
			return "", fail("ENVIRONMENT_BUILD_RESOURCE_CONFLICT")
		}
	} else {
		if !isDockerStatus(err, 404) {
			return "", fail("ENVIRONMENT_BUILD_IMAGE_UNAVAILABLE")
		}
		if err = observe("pulling_image"); err != nil {
			return "", err
		}
		if in.Source.RegistryCredentialID == nil && d.image(ctx, in.Source.ImageReference) != nil {
			return "", fail("ENVIRONMENT_BUILD_IMAGE_UNAVAILABLE")
		}
		var base struct{ Config map[string]any }
		if d.json(ctx, "GET", "/images/"+url.PathEscape(in.Source.ImageReference)+"/json", nil, &base) != nil {
			return "", fail("ENVIRONMENT_BUILD_IMAGE_UNAVAILABLE")
		}
		if err = observe("building"); err != nil {
			return "", err
		}
		if d.json(ctx, "POST", "/networks/create", map[string]any{"Name": name, "Driver": "bridge", "Labels": labels}, nil) != nil {
			return "", fail("ENVIRONMENT_BUILD_START_FAILED")
		}
		// A fresh container receives only this explicit recipe. No Workspace,
		// host path, Docker socket, credential or user volume enters the build.
		host := map[string]any{"NetworkMode": name, "CapDrop": []string{"ALL"}, "CapAdd": []string{"CHOWN", "FOWNER", "DAC_OVERRIDE", "SETUID", "SETGID"}, "SecurityOpt": []string{"no-new-privileges:true"}, "Memory": int64(2 << 30), "NanoCpus": int64(1_000_000_000), "PidsLimit": 512, "LogConfig": map[string]any{"Type": "none"}}
		var created struct{ ID string }
		payload := map[string]any{"Image": in.Source.ImageReference, "User": "0:0", "WorkingDir": "/tmp", "Entrypoint": []string{"/bin/sh", "-eu", "-c"}, "Cmd": []string{in.Build.Script}, "Env": []string{"HOME=/tmp"}, "Labels": labels, "HostConfig": host}
		if d.json(ctx, "POST", "/containers/create?name="+url.QueryEscape(name), payload, &created) != nil {
			return "", fail("ENVIRONMENT_BUILD_START_FAILED")
		}
		if d.json(ctx, "POST", "/containers/"+created.ID+"/start", nil, nil) != nil {
			return "", fail("ENVIRONMENT_BUILD_START_FAILED")
		}
		var exited struct{ StatusCode int }
		if d.json(ctx, "POST", "/containers/"+created.ID+"/wait?condition=not-running", nil, &exited) != nil {
			return "", fail("ENVIRONMENT_BUILD_SCRIPT_FAILED")
		}
		if exited.StatusCode != 0 {
			return "", fail("ENVIRONMENT_BUILD_SCRIPT_FAILED")
		}
		if err = observe("saving_image"); err != nil {
			return "", err
		}
		baseLabels, _ := base.Config["Labels"].(map[string]any)
		if baseLabels == nil {
			baseLabels = map[string]any{}
		}
		for key, value := range labels {
			baseLabels[key] = value
		}
		base.Config["Labels"] = baseLabels
		base.Config["User"] = in.Source.RunUser
		if base.Config["Cmd"] == nil {
			base.Config["Cmd"] = []string{}
		}
		if base.Config["Entrypoint"] == nil {
			base.Config["Entrypoint"] = []string{}
		}
		var committed struct{ ID string }
		query := url.Values{"container": {created.ID}, "repo": {repo}, "tag": {tag}, "pause": {"true"}, "comment": {"Rock explicit environment recipe"}}
		if d.json(ctx, "POST", "/commit?"+query.Encode(), base.Config, &committed) != nil {
			return "", fail("ENVIRONMENT_BUILD_SAVE_FAILED")
		}
	}
	if err = observe("publishing"); err != nil {
		return "", err
	}
	authorization := "e30="
	if in.Build.PublishCredentialID != nil {
		source, ok := d.RegistryCredentials.(RegistryPublishCredentialSource)
		if !ok {
			return "", fail("REGISTRY_CREDENTIAL_UNAVAILABLE")
		}
		auth, loadErr := source.LoadPublish(ctx, in.Claim)
		if loadErr != nil {
			clear(auth.Secret)
			return "", fail("REGISTRY_CREDENTIAL_UNAVAILABLE")
		}
		authorization, err = registryAuthorization(auth, repo)
		if err != nil {
			return "", fail("REGISTRY_CREDENTIAL_UNAVAILABLE")
		}
	}
	request, err := http.NewRequestWithContext(ctx, "POST", "http://docker/v1.45/images/"+url.PathEscape(repo)+"/push?tag="+url.QueryEscape(tag), nil)
	if err != nil {
		return "", fail("ENVIRONMENT_BUILD_PUBLISH_FAILED")
	}
	request.Header.Set("X-Registry-Auth", authorization)
	defer request.Header.Del("X-Registry-Auth")
	response, err := d.client.Do(request)
	if err != nil {
		return "", fail("ENVIRONMENT_BUILD_PUBLISH_FAILED")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fail("ENVIRONMENT_BUILD_PUBLISH_FAILED")
	}
	decoder := json.NewDecoder(response.Body)
	for {
		var event struct {
			Error string
			Aux   struct{ Digest string }
		}
		err := decoder.Decode(&event)
		if err == io.EOF {
			break
		}
		if err != nil || event.Error != "" {
			return "", fail("ENVIRONMENT_BUILD_PUBLISH_FAILED")
		}
		if event.Aux.Digest != "" {
			image = repo + "@" + event.Aux.Digest
		}
	}
	// Some Engine backends omit the auxiliary digest event. Inspect the
	// published repository digests instead of parsing human-readable progress.
	if image == "" {
		var published struct{ RepoDigests []string }
		if d.json(ctx, "GET", "/images/"+url.PathEscape(repo+":"+tag)+"/json", nil, &published) != nil {
			return "", fail("ENVIRONMENT_BUILD_OUTPUT_INVALID")
		}
		for _, reference := range published.RepoDigests {
			if strings.HasPrefix(reference, repo+"@") {
				image = reference
				break
			}
		}
	}
	if !devenvironment.ValidImageReference(image) {
		return "", fail("ENVIRONMENT_BUILD_OUTPUT_INVALID")
	}
	if err = observe("cleaning_up"); err != nil {
		return "", err
	}
	return image, nil
}

func (d *Docker) CleanupBuild(ctx context.Context, in environmentbuild.Input) error {
	return d.cleanupEnvironmentBuild(ctx, "rock-build-"+in.Build.ID.String(), map[string]string{namespaceLabel: d.namespace, buildLabel: in.Build.ID.String(), "rock.controlplane.role": "environment-build"})
}

func (d *Docker) cleanupEnvironmentBuild(ctx context.Context, name string, labels map[string]string) error {
	owned := func(stored map[string]string) bool {
		for key, value := range labels {
			if stored[key] != value {
				return false
			}
		}
		return true
	}
	var container struct {
		ID     string
		Config struct{ Labels map[string]string }
	}
	err := d.json(ctx, "GET", "/containers/"+url.PathEscape(name)+"/json", nil, &container)
	if err == nil {
		if !owned(container.Config.Labels) {
			return environmentbuild.Fail("ENVIRONMENT_BUILD_RESOURCE_CONFLICT")
		}
		if err = d.json(ctx, "DELETE", "/containers/"+container.ID+"?force=1&v=1", nil, nil); err != nil {
			return err
		}
	} else if !isDockerStatus(err, 404) {
		return err
	}
	var network struct {
		ID     string
		Labels map[string]string
	}
	err = d.json(ctx, "GET", "/networks/"+url.PathEscape(name), nil, &network)
	if isDockerStatus(err, 404) {
		return nil
	}
	if err != nil {
		return err
	}
	if !owned(network.Labels) {
		return environmentbuild.Fail("ENVIRONMENT_BUILD_RESOURCE_CONFLICT")
	}
	return d.json(ctx, "DELETE", "/networks/"+network.ID, nil, nil)
}
