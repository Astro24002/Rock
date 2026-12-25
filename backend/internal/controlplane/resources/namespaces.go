package resources

import (
	"context"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/namespaceops"
)

type Namespace struct {
	Name      string    `json:"name"`
	UID       uuid.UUID `json:"uid"`
	Reserved  bool      `json:"-"`
	Protected bool      `json:"-"`
}

// Exact lookup works even when the SA can get only named namespaces, not list them.
func (r *Reader) DiscoverNamespaces(ctx context.Context, name string) ([]Namespace, error) {
	if name != "" && (len(name) > 63 || !namespaceName.MatchString(name)) {
		return nil, ErrKind
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c, err := r.connect("default")
	if err != nil {
		return nil, err
	}
	defer c.client.CloseIdleConnections()
	defer clear(c.token)
	local, _ := os.ReadFile(r.serviceAccount + "/namespace")
	installation := strings.TrimSpace(string(local))
	const path = "/api/v1/namespaces?limit=100"
	next := path
	result := []Namespace{}
	for page := 0; page < 25; page++ {
		var list struct {
			Metadata struct{ Continue string }
			Items    []namespaceObject
		}
		if name == "" {
			if err := c.get(ctx, next, "application/json", &list); err != nil {
				// Do not report partial inventory as a successful cluster-wide list.
				return nil, err
			}
		}
		if name != "" {
			var item namespaceObject
			if err := c.get(ctx, "/api/v1/namespaces/"+name, "application/json", &item); err != nil {
				return nil, err
			}
			if item.Metadata.Name != name {
				return nil, ErrChanged
			}
			list.Items = []namespaceObject{item}
		}
		if list.Items == nil || len(list.Items) > 100 {
			return nil, ErrUnavailable
		}
		for _, item := range list.Items {
			m := item.Metadata
			if m.UID == uuid.Nil || len(m.Name) > 63 || !namespaceName.MatchString(m.Name) {
				return nil, ErrUnavailable
			}
			_, created := m.Labels[namespaceops.OperationLabel]
			result = append(result, Namespace{Name: m.Name, UID: m.UID,
				Reserved:  namespaceops.CheckName(m.Name, installation) != nil,
				Protected: created || m.DeletionTimestamp != nil || item.Status.Phase != "Active"})
		}
		if list.Metadata.Continue == "" {
			return result, nil
		}
		next = path + "&continue=" + url.QueryEscape(list.Metadata.Continue)
	}
	return nil, ErrLimit
}
