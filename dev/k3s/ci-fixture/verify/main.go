package main

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("expected one subject")
	}
	if os.Args[0] == "/verify-deployment" {
		if err := verifyDeployment(os.Args[1]); err != nil {
			log.Fatal(err)
		}
		return
	}
	image := os.Args[1]
	prefix := os.Getenv("ROCK_FIXTURE_REGISTRY") + "/rock-ci/fixture@"
	digest, ok := strings.CutPrefix(image, prefix)
	if !ok || !regexp.MustCompile(`^sha256:[a-f0-9]{64}$`).MatchString(digest) {
		log.Fatal("unexpected registry, repository or digest")
	}
	// Let Argo collect an empty output on a policy failure without recording proof.
	if err := os.WriteFile("/tmp/verified-image", nil, 0600); err != nil {
		log.Fatal(err)
	}
	if err := verify(image, digest); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile("/tmp/verified-image", []byte(image), 0600); err != nil {
		log.Fatal(err)
	}
	log.Print("verified pinned image config and source layer")
}

type imageConfig struct {
	OS, Architecture string
	Config           struct {
		User       string
		Entrypoint []string
		Labels     map[string]string
	}
}

func readConfig(image string) (imageConfig, error) {
	var cfg imageConfig
	data, err := exec.Command("crane", "config", image).Output()
	if err != nil {
		var failure *exec.ExitError
		if errors.As(err, &failure) {
			return cfg, fmt.Errorf("cannot read local image config: %s", bytes.TrimSpace(failure.Stderr))
		}
		return cfg, fmt.Errorf("cannot read local image config: %w", err)
	}
	err = json.Unmarshal(data, &cfg)
	return cfg, err
}

func verify(image, digest string) error {
	actual, err := exec.Command("crane", "digest", image).Output()
	if err != nil || strings.TrimSpace(string(actual)) != digest {
		return fmt.Errorf("manifest digest verification failed")
	}
	cfg, err := readConfig(image)
	if err != nil || cfg.OS != "linux" || cfg.Architecture != "amd64" || len(cfg.Config.Entrypoint) != 1 || cfg.Config.Entrypoint[0] != "/app" || cfg.Config.User != "1000:1000" {
		return fmt.Errorf("image violates non-root runtime contract")
	}
	commit := cfg.Config.Labels["org.opencontainers.image.revision"]
	if !regexp.MustCompile(`^[a-f0-9]{40}$`).MatchString(commit) {
		return fmt.Errorf("missing immutable source commit")
	}
	app, err := os.ReadFile("/fixture-app")
	if err != nil {
		return err
	}
	cmd := exec.Command("crane", "export", image, "-")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	reader := tar.NewReader(io.LimitReader(stdout, 32<<20))
	found := make(map[string]bool)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(header.Name, "./")
		if header.Typeflag != tar.TypeReg {
			continue
		}
		if found[name] || header.Size > 16<<20 {
			return fmt.Errorf("unexpected layer file")
		}
		body, err := io.ReadAll(reader)
		if err != nil {
			return err
		}
		switch name {
		case "app":
			if sha256.Sum256(body) != sha256.Sum256(app) || header.Mode&0111 == 0 {
				return fmt.Errorf("unexpected application executable")
			}
		case "source/commit":
			if string(body) != commit {
				return fmt.Errorf("source commit differs from image config")
			}
		case "source/run":
			if !runID.Match(body) || string(body) != cfg.Config.Labels["rock.dev.ci-run"] {
				return fmt.Errorf("source run differs from image config")
			}
		case "source/README":
			if fmt.Sprintf("%x", sha256.Sum256(body)) != cfg.Config.Labels["rock.dev.source-sha256"] {
				return fmt.Errorf("source layer digest mismatch")
			}
		default:
			return fmt.Errorf("unexpected image content: %s", name)
		}
		found[name] = true
	}
	if err := cmd.Wait(); err != nil {
		return err
	}
	if len(found) != 4 {
		return fmt.Errorf("incomplete image")
	}
	return nil
}
