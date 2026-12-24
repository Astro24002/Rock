package resources

import (
	"bytes"
	"context"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

type Event struct {
	UID  uuid.UUID  `json:"uid"`
	Wide []WideCell `json:"wide,omitempty"`
	DiagnosticEvent
	Object EventObject `json:"object"`
	at     time.Time
}

type EventObject struct {
	Kind string    `json:"kind"`
	Name string    `json:"name"`
	UID  uuid.UUID `json:"uid"`
}

// Decode UIDs as strings so a malformed reference can be skipped independently.
type eventRecord struct {
	wide     []WideCell
	Metadata struct {
		Namespace, UID    string
		CreationTimestamp time.Time
	}
	InvolvedObject                           struct{ APIVersion, Kind, Namespace, Name, UID string }
	Type, Reason                             string
	Count                                    int
	LastTimestamp, EventTime, FirstTimestamp time.Time
	Series                                   struct {
		Count            int
		LastObservedTime time.Time
	}
}

func (e eventRecord) summary() (DiagnosticEvent, time.Time) {
	if e.Type != "Normal" && e.Type != "Warning" {
		e.Type = "Other"
	}
	item := DiagnosticEvent{Type: e.Type, Reason: eventReason(e.Reason), Count: max(1, e.Count, e.Series.Count)}
	for _, at := range []time.Time{e.Series.LastObservedTime, e.LastTimestamp, e.EventTime, e.FirstTimestamp, e.Metadata.CreationTimestamp} {
		if !at.IsZero() {
			item.At = at.UTC().Format(time.RFC3339Nano)
			return item, at
		}
	}
	return item, time.Time{}
}

func (c *connection) readEvents(ctx context.Context, ns string, q url.Values, visit func(eventRecord)) error {
	path := "/api/v1/namespaces/" + ns + "/events?"
	q.Set("limit", "100")
	accept := "application/json"
	wide := !q.Has("fieldSelector")
	if wide {
		q.Set("includeObject", "Object")
		accept = tableAccept + "," + accept
	}
	for page := 0; page < 25; page++ {
		var list collectionPage[eventRecord]
		if err := c.get(ctx, path+q.Encode(), accept, &list); err != nil {
			return err
		}
		rows, err := list.unpack("events", wide, false)
		if err != nil {
			return err
		}
		if len(list.Items) > 100 || len(list.Metadata.Continue) > 4096 {
			return ErrLimit
		}
		for i, e := range list.Items {
			if e.Metadata.Namespace == ns && e.InvolvedObject.Namespace == ns {
				if rows != nil {
					e.wide = rows[i]
				}
				visit(e)
			}
		}
		if list.Metadata.Continue == "" {
			return nil
		}
		q.Set("continue", list.Metadata.Continue)
	}
	return ErrLimit
}

var resourceKinds = map[string]struct{ version, path string }{
	"Pod":                   {"v1", "pods"},
	"Deployment":            {"apps/v1", "deployments"},
	"ReplicaSet":            {"apps/v1", "replicasets"},
	"StatefulSet":           {"apps/v1", "statefulsets"},
	"DaemonSet":             {"apps/v1", "daemonsets"},
	"Job":                   {"batch/v1", "jobs"},
	"CronJob":               {"batch/v1", "cronjobs"},
	"Service":               {"v1", "services"},
	"Ingress":               {"networking.k8s.io/v1", "ingresses"},
	"ConfigMap":             {"v1", "configmaps"},
	"Secret":                {"v1", "secrets"},
	"PersistentVolumeClaim": {"v1", "persistentvolumeclaims"},
}

func (e eventRecord) project() (Event, bool) {
	ref := e.InvolvedObject
	kind, ok := resourceKinds[ref.Kind]
	// Secret references stay excluded from the event feed for all roles.
	if !ok || ref.Kind == "Secret" || ref.APIVersion != kind.version || !validObjectName(ref.Name) {
		return Event{}, false
	}
	if ref.Kind == "Service" && (len(ref.Name) > 63 || strings.Contains(ref.Name, ".")) {
		return Event{}, false
	}
	uid, err := uuid.Parse(e.Metadata.UID)
	if err != nil || uid == uuid.Nil || uid.String() != e.Metadata.UID {
		return Event{}, false
	}
	objectUID, err := uuid.Parse(ref.UID)
	if err != nil || objectUID == uuid.Nil || objectUID.String() != ref.UID {
		return Event{}, false
	}
	summary, at := e.summary()
	return Event{UID: uid, Wide: e.wide, DiagnosticEvent: summary, Object: EventObject{Kind: kind.path, Name: ref.Name, UID: objectUID}, at: at}, true
}

func (r *Reader) ListEvents(ctx context.Context, team uuid.UUID, ns string) ([]Event, error) {
	nsID, err := r.diagnosticGrant(ctx, team, ns, uuid.Nil)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	c, err := r.connect(ns)
	if err != nil {
		return nil, err
	}
	defer c.client.CloseIdleConnections()
	defer clear(c.token)
	if err := c.verify(ctx, ns, nsID); err != nil {
		return nil, err
	}
	items := []Event{}
	err = c.readEvents(ctx, ns, url.Values{}, func(e eventRecord) {
		if item, ok := e.project(); ok {
			items = append(items, item)
		}
	})
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(items, func(a, b Event) int {
		if order := b.at.Compare(a.at); order != 0 {
			return order
		}
		return bytes.Compare(a.UID[:], b.UID[:])
	})
	if err := c.verify(ctx, ns, nsID); err != nil {
		return nil, err
	}
	if _, err := r.diagnosticGrant(ctx, team, ns, nsID); err != nil {
		return nil, err
	}
	return items, nil
}
