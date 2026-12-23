package resources

import (
	"context"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
)

type Namespace struct {
	Name string    `json:"name"`
	UID  uuid.UUID `json:"uid"`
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
				// A namespaced admin binding permits GET on its own namespace, not a cluster list.
				if err != ErrRBAC || page != 0 {
					return nil, err
				}
				local, readErr := os.ReadFile(r.serviceAccount + "/namespace")
				name = strings.TrimSpace(string(local))
				if readErr != nil || len(name) > 63 || !namespaceName.MatchString(name) {
					return nil, err
				}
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
			if m.DeletionTimestamp == nil && item.Status.Phase == "Active" {
				result = append(result, Namespace{Name: m.Name, UID: m.UID})
			}
		}
		if list.Metadata.Continue == "" {
			if name != "" && len(result) == 0 {
				return nil, ErrChanged
			}
			return result, nil
		}
		next = path + "&continue=" + url.QueryEscape(list.Metadata.Continue)
	}
	return nil, ErrLimit
}
