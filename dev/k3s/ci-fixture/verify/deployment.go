package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

var (
	runID       = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
	digestValue = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	serviceName = regexp.MustCompile(`^(rock-drill-[a-f0-9]{8})-(frontend|backend)$`)
)

func verifyDeployment(subject string) error {
	var d struct {
		Namespace string
		PlanHash  string `json:"plan_hash"`
		Services  []struct {
			Name, Image string
			Port        int
		}
	}
	if err := json.Unmarshal([]byte(subject), &d); err != nil || d.Namespace != "rock-dev-delivery" || !digestValue.MatchString(d.PlanHash) || len(d.Services) != 2 {
		return fmt.Errorf("unexpected development deployment subject")
	}
	if err := os.WriteFile("/tmp/verified-plan-hash", nil, 0600); err != nil {
		return err
	}
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	var app, previous string
	for _, svc := range d.Services {
		name := serviceName.FindStringSubmatch(svc.Name)
		digest, ok := strings.CutPrefix(svc.Image, os.Getenv("ROCK_FIXTURE_REGISTRY")+"/rock-ci/fixture@")
		if len(name) != 3 || svc.Port != 8080 || !ok || !digestValue.MatchString(digest) || (app != "" && (app != name[1] || previous == svc.Name)) {
			return fmt.Errorf("unexpected development service")
		}
		app, previous = name[1], svc.Name
		cfg, err := readConfig(svc.Image)
		if err != nil {
			return fmt.Errorf("read provenance for %s: %w", svc.Name, err)
		}
		if !runID.MatchString(cfg.Config.Labels["rock.dev.ci-run"]) {
			return fmt.Errorf("invalid image provenance for %s", svc.Name)
		}
		base := "http://" + svc.Name + ".rock-dev-delivery.svc.cluster.local:8080"
		health, _, err := fetch(client, base+"/healthz")
		if err != nil {
			return fmt.Errorf("health request for %s: %w", svc.Name, err)
		}
		if string(health) != "ok\n" {
			return fmt.Errorf("health failed for %s", svc.Name)
		}
		body, headers, err := fetch(client, base+"/")
		if err != nil || headers.Get("X-CI-Run") != cfg.Config.Labels["rock.dev.ci-run"] || headers.Get("X-Source-Commit") != cfg.Config.Labels["org.opencontainers.image.revision"] || fmt.Sprintf("%x", sha256.Sum256(body)) != cfg.Config.Labels["rock.dev.source-sha256"] {
			return fmt.Errorf("live content or provenance differs for %s", svc.Name)
		}
		fmt.Printf("verified %s at %s\n", svc.Name, digest)
	}
	return os.WriteFile("/tmp/verified-plan-hash", []byte(d.PlanHash), 0600)
}

func fetch(client *http.Client, address string) ([]byte, http.Header, error) {
	resp, err := client.Get(address)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || resp.StatusCode != http.StatusOK || len(body) >= 1<<20 {
		return nil, nil, fmt.Errorf("unexpected service response")
	}
	return body, resp.Header, nil
}
