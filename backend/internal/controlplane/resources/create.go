package resources

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
)

var (
	ErrPlan              = errors.New("resource preflight expired or changed")
	ErrCreationProtected = errors.New("environment does not allow direct creation")
)

type CreationItem struct {
	Kind       string   `json:"kind"`
	Name       string   `json:"name"`
	Collection string   `json:"collection"`
	Status     string   `json:"status"`
	Message    string   `json:"message,omitempty"`
	UID        string   `json:"uid,omitempty"`
	Removed    []string `json:"removed,omitempty"`
}

type CreationResult struct {
	PlanID  *uuid.UUID     `json:"plan_id,omitempty"`
	Items   []CreationItem `json:"items"`
	Preview []objectMap    `json:"preview,omitempty"`
}

// Only return the normalized request, never the object returned by admission.
// Keep the preview separate from the summaries persisted with the receipt.
func creationPreview(doc objectMap) objectMap {
	if doc["kind"] != "Secret" {
		return doc
	}
	preview := maps.Clone(doc)
	for _, key := range []string{"data", "stringData", "binaryData"} {
		if _, present := doc[key]; !present {
			continue
		}
		values := objectMap{}
		for name := range child(doc, key) {
			values[name] = "[redacted]"
		}
		preview[key] = values
	}
	return preview
}

// Persist only an identity-bound receipt and safe summaries, never Kubernetes payloads.
type ResourceSubmission struct {
	ID                                                    uuid.UUID `gorm:"primaryKey"`
	TeamID, ActorID, MembershipID, NamespaceUID, Revision uuid.UUID
	Namespace, Digest, Status, Items                      string
	CreatedAt, UpdatedAt                                  time.Time
}

type SubmissionStore interface {
	CreationGrant(context.Context, uuid.UUID, string) (Grant, error)
	SavePreflight(context.Context, *ResourceSubmission) error
	ClaimPreflight(context.Context, ResourceSubmission) error
	FinishCreation(context.Context, uuid.UUID, string, string) error
}

type Creator struct {
	Reader *Reader
	Store  SubmissionStore
}

type CreationRequest struct {
	Documents []map[string]any `json:"documents"`
	PlanID    *uuid.UUID       `json:"plan_id,omitempty"`
}

func (s *Creator) Submit(ctx context.Context, team, actor, member uuid.UUID, ns string, request CreationRequest, recheck func() error) (CreationResult, error) {
	if len(ns) > 63 || !namespaceName.MatchString(ns) || len(request.Documents) == 0 || len(request.Documents) > 10 {
		return CreationResult{}, ErrKind
	}
	ctx, cancel := context.WithTimeout(ctx, 24*time.Second)
	defer cancel()
	grant, err := s.Store.CreationGrant(ctx, team, ns)
	if err != nil {
		return CreationResult{}, err
	}
	if grant.Team != team || grant.Namespace != ns || grant.UID == uuid.Nil || grant.Revision == uuid.Nil || strings.HasPrefix(ns, "kube-") {
		return CreationResult{}, ErrDenied
	}
	result := CreationResult{Items: make([]CreationItem, len(request.Documents))}
	bodies := make([][]byte, len(request.Documents))
	seen := map[string]bool{}
	invalid := false
	for i, doc := range request.Documents {
		item, data, e := prepareManifest(doc, grant)
		key := item.Kind + "/" + item.Name
		item.Status = "skipped"
		if e != nil {
			item.Status, item.Message = "failed", e.Error()
		} else if seen[key] {
			item.Status, item.Message = "failed", "同一批次存在重复资源"
		}
		if item.Status == "failed" {
			invalid = true
		}
		seen[key] = true
		result.Items[i], bodies[i] = item, data
	}
	if invalid {
		return result, nil
	}
	dry := request.PlanID == nil
	id := uuid.New()
	if !dry {
		id = *request.PlanID
	}
	h := sha256.New()
	h.Write(id[:])
	for _, body := range bodies {
		h.Write(body)
		h.Write([]byte{0})
	}
	record := ResourceSubmission{ID: id, TeamID: team, ActorID: actor, MembershipID: member, Namespace: ns, NamespaceUID: grant.UID, Revision: grant.Revision, Digest: hex.EncodeToString(h.Sum(nil))}
	c, err := s.Reader.connect(ns)
	if err != nil {
		return CreationResult{}, err
	}
	defer clear(c.token)
	defer c.client.CloseIdleConnections()
	if !dry {
		if err := s.Store.ClaimPreflight(ctx, record); err != nil {
			return CreationResult{}, err
		}
	}
	status := "created"
	if dry {
		status = "checked"
	}
	for i, body := range bodies {
		item := &result.Items[i]
		// Kubernetes create is not transactional. Stop on the first real failure; never roll back by name.
		if err := c.verify(ctx, ns, grant.UID); err != nil {
			item.Status, item.Message = "failed", "无法确认命名空间 UID 或状态，请刷新后重试"
		} else if current, e := s.Store.CreationGrant(ctx, team, ns); e != nil || current.Revision != grant.Revision || current.UID != grant.UID || current.Team != team || current.Namespace != ns || recheck() != nil {
			item.Status, item.Message = "failed", "登录或授权已变化，请重新预检查"
		} else {
			c.postObject(ctx, ns, item, body, dry)
		}
		if item.Status == "checked" || item.Status == "created" {
			continue
		}
		status = "failed"
		if !dry {
			if i > 0 {
				status = "partial"
			}
			if item.Status == "unknown" {
				status = "unknown"
			}
			break
		}
	}
	items, _ := json.Marshal(result.Items)
	if dry {
		record.Status, record.Items = status, string(items)
		if err := s.Store.SavePreflight(ctx, &record); err != nil {
			return CreationResult{}, err
		}
		if status == "checked" {
			result.PlanID = &id
			for _, doc := range request.Documents {
				result.Preview = append(result.Preview, creationPreview(doc))
			}
		}
	} else {
		finish, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer stop()
		if err := s.Store.FinishCreation(finish, id, status, string(items)); err != nil {
			return CreationResult{}, ErrUnavailable
		}
	}
	return result, nil
}

func (c *connection) postObject(ctx context.Context, ns string, item *CreationItem, body []byte, dry bool) {
	group := workloadGroups[item.Collection]
	if group == "" {
		group = infrastructureGroups[item.Collection]
	}
	path := group + "/namespaces/" + ns + "/" + item.Collection + "?fieldValidation=Strict"
	if dry {
		path += "&dryRun=All"
	}
	item.Status, item.Message = "unknown", "创建结果未知，请先刷新资源列表核对"
	if dry {
		item.Status, item.Message = "failed", "集群预检查失败，请重试"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+path, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+string(c.token))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	res, err := c.client.Do(req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	// Never forward Status.message or the returned object: both may contain secrets.
	switch res.StatusCode {
	case http.StatusCreated:
		var obj struct{ Metadata identity }
		if json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&obj) != nil || obj.Metadata.Name != item.Name || obj.Metadata.Namespace != ns {
			return
		}
		if dry {
			item.Status, item.Message = "checked", ""
		} else if obj.Metadata.UID != uuid.Nil {
			item.Status, item.Message, item.UID = "created", "", obj.Metadata.UID.String()
		}
	case 409:
		item.Status, item.Message = "failed", "资源已存在，不会覆盖"
	case 401, 403:
		item.Status, item.Message = "failed", "集群拒绝创建，请检查服务账号、配额及准入策略"
	case 400, 422:
		item.Status, item.Message = "failed", "资源定义无效，请检查字段、类型及必填项"
	case 404:
		item.Status, item.Message = "failed", "命名空间或 API 不存在"
	case 413:
		item.Status, item.Message = "failed", "资源定义过大"
	case 429:
		item.Status, item.Message = "failed", "集群限流，请稍后重新预检查"
	}
}
