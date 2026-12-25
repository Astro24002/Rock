// Package namespaceops implements the single-cluster namespace lifecycle. It
// deliberately has no Apply, patch, finalizer, or arbitrary endpoint API.
package namespaceops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"rock/internal/controlplane/credential"
)

var (
	ErrUnavailable = errors.New("cannot verify Kubernetes response")
	ErrReserved    = errors.New("reserved namespace")
	ErrExists      = errors.New("namespace already exists")
	ErrChanged     = errors.New("namespace identity changed")
	ErrAbsent      = errors.New("namespace not found")
	dnsLabel       = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
)

const namespaces = "/api/v1/namespaces"
const OperationLabel = "rock.dev/creation-operation"

type Client struct {
	http                   *http.Client
	endpoint, installation string
	token                  []byte
}

func InCluster() (*Client, error) {
	const mount = "/var/run/secrets/kubernetes.io/serviceaccount/"
	ns, err := os.ReadFile(mount + "namespace")
	if err != nil || !ValidName(strings.TrimSpace(string(ns))) {
		return nil, ErrUnavailable
	}
	ca, err := os.ReadFile(mount + "ca.crt")
	if err != nil || len(ca) == 0 {
		return nil, ErrUnavailable
	}
	cfg := credential.KubeConfig{Endpoint: "https://kubernetes.default.svc", Namespace: strings.TrimSpace(string(ns)), CAPEM: string(ca)}
	h, err := cfg.Client()
	if err != nil {
		return nil, ErrUnavailable
	}
	token, err := os.ReadFile(mount + "token")
	if err != nil || len(bytes.TrimSpace(token)) == 0 {
		return nil, ErrUnavailable
	}
	return &Client{http: h, endpoint: cfg.Endpoint, installation: cfg.Namespace, token: bytes.TrimSpace(token)}, nil
}

func (c *Client) Close() { clear(c.token); c.http.CloseIdleConnections() }

func ValidName(name string) bool { return len(name) <= 63 && dnsLabel.MatchString(name) }

func (c *Client) CheckName(name string) error {
	return CheckName(name, c.installation)
}

func CheckName(name, installation string) error {
	if !ValidName(name) || !ValidName(installation) || name == installation || name == "default" || strings.HasPrefix(name, "kube-") || strings.HasPrefix(name, "cattle-") || name == "local-path-storage" {
		return ErrReserved
	}
	return nil
}

// Never relay Kubernetes error bodies, tokens, or inventory item names.
func (c *Client) request(ctx context.Context, method, path string, payload any, accept string, result any) error {
	var body []byte
	if payload != nil {
		body, _ = json.Marshal(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint+path, bytes.NewReader(body))
	if err != nil {
		return ErrUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+string(c.token))
	req.Header.Set("Accept", accept)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return ErrUnavailable
	}
	defer res.Body.Close()
	if method == http.MethodDelete && (res.StatusCode == 200 || res.StatusCode == 202) {
		return nil
	}
	dec := json.NewDecoder(io.LimitReader(res.Body, 8<<20))
	if res.StatusCode != 200 || method != http.MethodGet {
		if method != http.MethodPost || res.StatusCode != 201 {
			var s struct {
				Kind, Reason string
				Details      struct{ Name, Kind string }
			}
			if dec.Decode(&s) != nil || s.Kind != "Status" || s.Details.Kind != "namespaces" {
				return ErrUnavailable
			}
			if method == http.MethodGet && res.StatusCode == 404 && s.Reason == "NotFound" && s.Details.Name != "" && path == namespaces+"/"+s.Details.Name {
				return ErrAbsent
			}
			if method == http.MethodPost && res.StatusCode == 409 && s.Reason == "AlreadyExists" {
				return ErrExists
			}
			return ErrUnavailable
		}
	}
	if dec.Decode(result) != nil || dec.Decode(new(any)) != io.EOF {
		return ErrUnavailable
	}
	return nil
}

type namespace struct {
	Kind, APIVersion string
	Metadata         struct {
		Name              string
		UID               uuid.UUID
		Labels            map[string]string
		DeletionTimestamp *string
	}
	Status struct{ Phase string }
}

func (n namespace) valid(name string) bool {
	return n.Kind == "Namespace" && n.APIVersion == "v1" && n.Metadata.Name == name && n.Metadata.UID != uuid.Nil
}

// Only the authenticated 201 response may establish the original UID. A
// matching label on a later GET is never a substitute for a lost receipt.
func (c *Client) Create(ctx context.Context, name string, op uuid.UUID) (uuid.UUID, error) {
	if err := c.CheckName(name); err != nil {
		return uuid.Nil, err
	}
	if op == uuid.Nil {
		return uuid.Nil, ErrChanged
	}
	payload := map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": name, "labels": map[string]string{OperationLabel: op.String()}}}
	var n namespace
	if err := c.request(ctx, http.MethodPost, namespaces, payload, "application/json", &n); err != nil {
		return uuid.Nil, err
	}
	if !n.valid(name) || n.Metadata.Labels[OperationLabel] != op.String() || n.Metadata.DeletionTimestamp != nil || n.Status.Phase != "Active" {
		return uuid.Nil, ErrUnavailable
	}
	return n.Metadata.UID, nil
}

func (c *Client) Verify(ctx context.Context, name string, uid uuid.UUID, active bool) error {
	if err := c.CheckName(name); err != nil {
		return err
	}
	var n namespace
	if err := c.request(ctx, http.MethodGet, namespaces+"/"+name, nil, "application/json", &n); err != nil {
		return err
	}
	if !n.valid(name) {
		return ErrUnavailable
	}
	if n.Metadata.UID != uid {
		return ErrChanged
	}
	if active && (n.Metadata.DeletionTimestamp != nil || n.Status.Phase != "Active") {
		return ErrUnavailable
	}
	return nil
}

func (c *Client) Delete(ctx context.Context, name string, uid uuid.UUID) error {
	if err := c.CheckName(name); err != nil {
		return err
	}
	if uid == uuid.Nil {
		return ErrChanged
	}
	body := map[string]any{"apiVersion": "v1", "kind": "DeleteOptions", "preconditions": map[string]uuid.UUID{"uid": uid}}
	return c.request(ctx, http.MethodDelete, namespaces+"/"+name, body, "application/json", nil)
}
