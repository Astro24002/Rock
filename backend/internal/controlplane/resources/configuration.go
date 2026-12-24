package resources

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"unicode/utf8"

	"github.com/google/uuid"
)

// The raw Kubernetes object is never the response type, even for a verified reveal.
type configurationObject struct {
	Metadata struct {
		identity
		ResourceVersion string
	}
	Type             string
	Data, BinaryData map[string]string
}

type Configuration struct {
	Version    string            `json:"resource_version"`
	Created    string            `json:"created"`
	Type       string            `json:"type,omitempty"`
	Data       map[string]string `json:"data"`
	BinaryData map[string]string `json:"binary_data,omitempty"`
}

type SecretValue struct {
	Value  string `json:"value"`
	Binary bool   `json:"binary"`
}

func (r *Reader) configuration(ctx context.Context, team uuid.UUID, ns, kind, name string, uid uuid.UUID) (*configurationObject, error) {
	if (kind != "secrets" && kind != "configmaps") || !validObjectName(name) || uid == uuid.Nil {
		return nil, ErrKind
	}
	return withNamespaceRead(ctx, r, team, ns, func(ctx context.Context, c *connection) (*configurationObject, error) {
		var obj configurationObject
		if err := c.get(ctx, "/api/v1/namespaces/"+ns+"/"+kind+"/"+name, "application/json", &obj); err != nil {
			return nil, err
		}
		m := obj.Metadata
		if m.Namespace != ns || m.Name != name || m.UID != uid || m.DeletionTimestamp != nil || m.ResourceVersion == "" {
			return nil, ErrChanged
		}
		return &obj, nil
	})
}

func (r *Reader) Configuration(ctx context.Context, team uuid.UUID, ns, kind, name string, uid uuid.UUID) (Configuration, error) {
	obj, err := r.configuration(ctx, team, ns, kind, name, uid)
	if err != nil {
		return Configuration{}, err
	}
	view := Configuration{Version: obj.Metadata.ResourceVersion, Created: obj.Metadata.CreationTimestamp, Data: map[string]string{}}
	if kind == "configmaps" {
		view.Data, view.BinaryData = obj.Data, obj.BinaryData
	} else {
		view.Type = obj.Type
		for key := range obj.Data {
			view.Data[key] = "[redacted]"
		}
	}
	return view, nil
}

func (r *Reader) SecretField(ctx context.Context, team uuid.UUID, ns, name string, uid uuid.UUID, version, key string) (SecretValue, error) {
	obj, err := r.configuration(ctx, team, ns, "secrets", name, uid)
	if err != nil {
		return SecretValue{}, err
	}
	encoded, ok := obj.Data[key]
	if !ok || version != obj.Metadata.ResourceVersion {
		return SecretValue{}, ErrChanged
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	defer clear(raw)
	if err != nil {
		return SecretValue{}, ErrUnavailable
	}
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return SecretValue{Value: hex.EncodeToString(raw), Binary: true}, nil
	}
	return SecretValue{Value: string(raw)}, nil
}
