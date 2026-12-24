package resources

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
	"rock/internal/controlplane/credential"
)

type HistoryPolicy struct {
	Versions    int `json:"versions"`
	Days        int `json:"days"`
	DeletedDays int `json:"deleted_days"`
}

func (p HistoryPolicy) Valid() bool {
	return p.Versions >= 1 && p.Versions <= 50 && p.Days >= 1 && p.Days <= 365 && p.DeletedDays >= 1 && p.DeletedDays <= p.Days
}

type HistoryStore interface {
	GrantSource
	HistoryPolicy(context.Context) (HistoryPolicy, error)
	SetHistoryPolicy(context.Context, uuid.UUID, HistoryPolicy) error
	Capture(context.Context, Grant, Snapshot) error
	MarkMissing(context.Context, Grant, string, map[uuid.UUID]bool, time.Time) error
	RemoveObject(context.Context, Grant, string, uuid.UUID, time.Time) error
	ReadHistory(context.Context, Grant, string, string, uuid.UUID, uint64, time.Time) (HistoryResult, error)
	PruneHistory(context.Context, time.Time) error
}

type History struct {
	Reader *Reader
	Store  HistoryStore
	Vault  *credential.Vault
}

type Snapshot struct {
	ID              uint64    `json:"id,string" gorm:"primaryKey"`
	Scope           string    `json:"-" gorm:"index"`
	Digest          string    `json:"-"`
	ResourceVersion string    `json:"resourceVersion"`
	ObservedAt      time.Time `json:"observed_at"`
	Manager         string    `json:"manager,omitempty"`
	Origin          string    `json:"origin"`
	KeyID           string    `json:"-"`
	Ciphertext      []byte    `json:"-"`
	Kind            string    `json:"-" gorm:"-"`
	Name            string    `json:"-" gorm:"-"`
	UID             uuid.UUID `json:"-" gorm:"-"`
}

func (Snapshot) TableName() string { return "resource_snapshots" }

type HistoryResult struct {
	Versions  []Snapshot `json:"versions"`
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
	YAML      string     `json:"yaml,omitempty"`
}

func HistoryScope(g Grant, kind, name string, uid uuid.UUID) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(g.Team.String()+"/"+g.UID.String()+"/"+kind+"/"+name+"/"+uid.String())))
}

func (s Snapshot) binding() string { return s.Scope + "/" + s.ResourceVersion + "/" + s.Digest }

func historyGroup(kind string) string {
	if kind == "replicasets" {
		return ""
	}
	if group := workloadGroups[kind]; group != "" {
		return group
	}
	return infrastructureGroups[kind]
}

func (h *History) Read(ctx context.Context, team uuid.UUID, ns, kind, name string, uid uuid.UUID, version uint64) (HistoryResult, error) {
	if historyGroup(kind) == "" || !validObjectName(name) || uid == uuid.Nil {
		return HistoryResult{}, ErrKind
	}
	if h.Vault == nil {
		return HistoryResult{}, ErrUnavailable
	}
	return withNamespaceRead(ctx, h.Reader, team, ns, func(ctx context.Context, c *connection) (HistoryResult, error) {
		grants, err := h.Reader.grants(ctx, team)
		g, ok := grants[ns]
		if err != nil || !ok {
			return HistoryResult{}, ErrDenied
		}
		if err := c.verify(ctx, ns, g.UID); err != nil {
			return HistoryResult{}, err
		}
		var check struct{}
		if err := c.get(ctx, historyGroup(kind)+"/namespaces/"+ns+"/"+kind+"?limit=1", metadataList, &check); err != nil {
			return HistoryResult{}, err
		}
		result, err := h.Store.ReadHistory(ctx, g, kind, name, uid, version, time.Now().UTC())
		if err != nil || version == 0 {
			return result, err
		}
		if len(result.Versions) != 1 || kind == "secrets" || kind == "pods" {
			return HistoryResult{}, ErrChanged
		}
		s := result.Versions[0]
		s.Scope = HistoryScope(g, kind, name, uid)
		payload, err := h.Vault.OpenSnapshot(s.binding(), credential.Envelope{KeyID: s.KeyID, Ciphertext: s.Ciphertext})
		if err != nil {
			return HistoryResult{}, ErrUnavailable
		}
		defer clear(payload)
		r, err := gzip.NewReader(bytes.NewReader(payload))
		if err != nil {
			return HistoryResult{}, ErrUnavailable
		}
		defer r.Close()
		raw, err := io.ReadAll(io.LimitReader(r, (8<<20)+1))
		defer clear(raw)
		var doc objectMap
		if err != nil || len(raw) > 8<<20 || yaml.Unmarshal(raw, &doc) != nil {
			return HistoryResult{}, ErrUnavailable
		}
		var out bytes.Buffer
		e := yaml.NewEncoder(&out)
		e.SetIndent(2)
		if e.Encode(doc) != nil || e.Close() != nil {
			return HistoryResult{}, ErrUnavailable
		}
		result.YAML = out.String()
		return result, nil
	})
}

// managedFields is only a client-supplied hint, never an authenticated actor.
func managerHint(meta objectMap) string {
	fields, _ := meta["managedFields"].([]any)
	var manager, latest string
	for _, field := range fields {
		m, _ := field.(objectMap)
		at, _ := m["time"].(string)
		v, _ := m["manager"].(string)
		if m["subresource"] == nil && at > latest && len(v) <= 128 {
			manager, latest = v, at
		}
	}
	return manager
}

func snapshot(g Grant, kind, origin string, raw json.RawMessage) (Snapshot, []byte, error) {
	var doc objectMap
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if len(raw) > 8<<20 || d.Decode(&doc) != nil {
		return Snapshot{}, nil, ErrUnavailable
	}
	meta := child(doc, "metadata")
	name, _ := meta["name"].(string)
	id, _ := meta["uid"].(string)
	uid, err := uuid.Parse(id)
	rv, _ := meta["resourceVersion"].(string)
	if err != nil || uid == uuid.Nil || !validObjectName(name) || meta["namespace"] != g.Namespace || rv == "" || len(rv) > 128 {
		return Snapshot{}, nil, ErrChanged
	}
	s := Snapshot{Scope: HistoryScope(g, kind, name, uid), Kind: kind, Name: name, UID: uid, ResourceVersion: rv, Origin: origin, ObservedAt: time.Now().UTC()}
	// Never copy Secret annotations, values or keys, even for kubectl apply.
	if kind == "secrets" || kind == "pods" {
		if kind == "secrets" {
			s.Digest = fmt.Sprintf("%x", sha256.Sum256([]byte(rv)))
		} else {
			s.Digest = s.Scope
		}
		return s, nil, nil
	}
	// List items may omit TypeMeta. Normalize them to match watch events.
	for label, ref := range resourceKinds {
		if ref.path == kind {
			if doc["kind"] != nil && doc["kind"] != label || doc["apiVersion"] != nil && doc["apiVersion"] != ref.version {
				return Snapshot{}, nil, ErrChanged
			}
			doc["kind"], doc["apiVersion"] = label, ref.version
			break
		}
	}
	s.Manager = managerHint(meta)
	delete(doc, "status")
	for _, k := range []string{"uid", "generation", "resourceVersion", "creationTimestamp", "deletionTimestamp", "deletionGracePeriodSeconds", "managedFields", "selfLink"} {
		delete(meta, k)
	}
	annotations := child(meta, "annotations")
	delete(annotations, "kubectl.kubernetes.io/last-applied-configuration")
	delete(annotations, "deployment.kubernetes.io/revision")
	if len(annotations) == 0 {
		delete(meta, "annotations")
	}
	data, err := json.Marshal(doc)
	if err != nil || len(data) > 8<<20 {
		return Snapshot{}, nil, ErrLimit
	}
	s.Digest = fmt.Sprintf("%x", sha256.Sum256(data))
	return s, data, nil
}

func (h *History) seal(s *Snapshot, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	var buf bytes.Buffer
	z, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if _, err := z.Write(data); err != nil {
		return err
	}
	if err := z.Close(); err != nil {
		return err
	}
	e, err := h.Vault.SealSnapshot(s.binding(), buf.Bytes())
	s.KeyID, s.Ciphertext = e.KeyID, e.Ciphertext
	return err
}
