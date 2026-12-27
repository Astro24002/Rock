package resources

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

var (
	ErrUnconfirmed       = errors.New("overwrite risk not acknowledged")
	ErrImageConfirmation = errors.New("image identity risk not acknowledged")
	ErrNoChange          = errors.New("no effective change")
	ErrBackend           = errors.New("ingress backend not found")
)

type EditStore interface {
	SubmissionStore
	DeliveryClaimed(context.Context, string, string, string) (bool, error)
}

type Editor struct {
	Reader *Reader
	Store  EditStore
}

type EditTarget struct {
	Team, Actor, Member, UID    uuid.UUID
	Namespace, Collection, Name string
}

type EditRequest struct {
	Version          string            `json:"resourceVersion"`
	Section          string            `json:"section"`
	Values           map[string]string `json:"values"`
	Changes          []FieldChange     `json:"changes,omitempty"`
	PlanID           *uuid.UUID        `json:"plan_id,omitempty"`
	Acknowledge      bool              `json:"acknowledge_overwrite,omitempty"`
	AcknowledgeImage bool              `json:"acknowledge_image_identity,omitempty"`
}

type FieldChange struct {
	Section string            `json:"section"`
	Values  map[string]string `json:"values"`
}

type SectionDiff struct {
	Section string            `json:"section"`
	Before  map[string]string `json:"before"`
	After   map[string]string `json:"after"`
}

type EditResult struct {
	Version           string            `json:"resourceVersion"`
	Helm              bool              `json:"helm,omitempty"`
	Managers          []string          `json:"managers,omitempty"`
	ImageIdentityRisk bool              `json:"image_identity_risk,omitempty"`
	ImageRisks        []string          `json:"image_risks,omitempty"`
	Sections          []EditSection     `json:"sections,omitempty"`
	Before            map[string]string `json:"before,omitempty"`
	After             map[string]string `json:"after,omitempty"`
	Diffs             []SectionDiff     `json:"diffs,omitempty"`
	PlanID            *uuid.UUID        `json:"plan_id,omitempty"`
}

func (t EditTarget) matches(obj objectMap) bool {
	meta := child(obj, "metadata")
	kind, _ := obj["kind"].(string)
	ref, ok := createKinds[kind]
	return ok && ref.collection == t.Collection && obj["apiVersion"] == ref.version && meta["uid"] == t.UID.String() && meta["namespace"] == t.Namespace && meta["name"] == t.Name && meta["deletionTimestamp"] == nil
}

func (result *EditResult) addManager(name string) {
	if !slices.Contains(result.Managers, name) {
		result.Managers = append(result.Managers, name)
	}
}

func (result *EditResult) detectManagers(meta objectMap) {
	labels, annotations := child(meta, "labels"), child(meta, "annotations")
	manager := strings.ToLower(fieldText(labels["app.kubernetes.io/managed-by"]))
	if meta["name"] == "rock-server" || labels["app.kubernetes.io/name"] == "rock" || manager == "rock" {
		result.addManager("Rock")
	}
	if labels["rock.dev/binding-id"] != nil {
		result.addManager("Rock Delivery")
	}
	if manager == "argocd" || labels["argocd.argoproj.io/instance"] != nil || annotations["argocd.argoproj.io/tracking-id"] != nil {
		result.addManager("Argo CD")
	}
	if manager == "helm" || annotations["meta.helm.sh/release-name"] != nil {
		result.Helm = true
		result.addManager("Helm")
	}
	if manager != "" && manager != "helm" && manager != "argocd" && manager != "rock" {
		result.addManager(fieldText(labels["app.kubernetes.io/managed-by"]))
	}
	if len(objects(meta, "ownerReferences")) > 0 {
		result.addManager("ownerReferences")
	}
}

func (e *Editor) Edit(ctx context.Context, t EditTarget, input *EditRequest, recheck func() error) (EditResult, error) {
	var empty EditResult
	ns := t.Namespace
	if (t.Collection != "deployments" && t.Collection != "services" && t.Collection != "ingresses") || !validObjectName(t.Name) || t.UID == uuid.Nil || !namespaceName.MatchString(ns) || len(ns) > 63 {
		return empty, ErrKind
	}
	ctx, cancel := context.WithTimeout(ctx, 24*time.Second)
	defer cancel()
	g, err := e.Store.CreationGrant(ctx, t.Team, ns)
	if err != nil {
		return empty, err
	}
	if g.Team != t.Team || g.Namespace != ns || g.UID == uuid.Nil || g.Revision == uuid.Nil || strings.HasPrefix(ns, "kube-") {
		return empty, ErrDenied
	}
	c, err := e.Reader.connect(ns)
	if err != nil {
		return empty, err
	}
	defer clear(c.token)
	defer c.client.CloseIdleConnections()
	if err = c.verify(ctx, ns, g.UID); err != nil {
		return empty, err
	}
	path := historyGroup(t.Collection) + "/namespaces/" + ns + "/" + t.Collection + "/" + t.Name
	var obj objectMap
	if err = c.get(ctx, path, "application/json", &obj); err != nil {
		return empty, err
	}
	meta := child(obj, "metadata")
	rv, _ := meta["resourceVersion"].(string)
	if !t.matches(obj) || rv == "" || input != nil && input.Version != rv {
		return empty, ErrChanged
	}
	template := child(child(obj, "spec"), "template")
	result := EditResult{Version: rv}
	result.detectManagers(meta)
	result.detectManagers(child(template, "metadata"))
	kind := obj["kind"].(string)
	claimed, err := e.Store.DeliveryClaimed(ctx, ns, kind, t.Name)
	if err != nil {
		return empty, err
	}
	if claimed {
		result.addManager("Rock Delivery")
	}
	check := func() error {
		if err := c.verify(ctx, ns, g.UID); err != nil {
			return err
		}
		current, err := e.Store.CreationGrant(ctx, t.Team, ns)
		if err != nil {
			return err
		}
		if current.UID != g.UID || current.Revision != g.Revision || current.Namespace != ns || current.Team != t.Team {
			return ErrDenied
		}
		currentClaim, err := e.Store.DeliveryClaimed(ctx, ns, kind, t.Name)
		if err != nil {
			return err
		}
		if currentClaim != claimed {
			return ErrChanged
		}
		return recheck()
	}
	if input == nil {
		if err = check(); err != nil {
			return empty, err
		}
		result.Sections = editSections(obj)
		return result, nil
	}
	keys, changes, err := c.prepareChanges(ctx, t, obj, input)
	if err != nil {
		return empty, err
	}
	if slices.Contains(keys, "replicas") {
		scaled, err := c.checkScale(ctx, t.Namespace, t.Name)
		if err != nil {
			return empty, err
		}
		if scaled {
			result.addManager("HPA")
		}
	}
	if err = check(); err != nil {
		return empty, err
	}
	ops := []operation{{"test", "/metadata/uid", t.UID.String()}, {"test", "/metadata/resourceVersion", rv}}
	body, _ := json.Marshal(append(ops, changes...))
	preview, err := c.patchFields(ctx, path, body, true)
	if err != nil {
		return empty, err
	}
	if !t.matches(preview) {
		return empty, ErrChanged
	}
	result.detectManagers(child(preview, "metadata"))
	result.detectManagers(child(child(child(preview, "spec"), "template"), "metadata"))
	if input.PlanID != nil && len(result.Managers) > 0 && !input.Acknowledge {
		return empty, ErrUnconfirmed
	}
	before, after := sectionIndex(obj), sectionIndex(preview)
	for _, key := range keys {
		if after[key].Values == nil {
			return empty, ErrChanged
		}
		if !maps.Equal(before[key].Values, after[key].Values) {
			result.Diffs = append(result.Diffs, SectionDiff{key, before[key].Values, after[key].Values})
			if strings.HasPrefix(key, "image:") {
				result.ImageIdentityRisk = true
			}
		}
	}
	if len(result.Diffs) == 0 {
		return empty, ErrNoChange
	}
	if result.ImageIdentityRisk {
		// Include admission-injected risks in the single-use receipt, without exposing credentials.
		result.ImageRisks = imageChangeRisks(template, child(child(preview, "spec"), "template"))
		for _, diff := range result.Diffs {
			if strings.HasPrefix(diff.Section, "image:") && imageSourceChanged(diff.Before["image"], diff.After["image"]) {
				result.ImageRisks = append(result.ImageRisks, "image_source")
				break
			}
		}
		if input.PlanID != nil && !input.AcknowledgeImage {
			return empty, ErrImageConfirmation
		}
	}
	if input.Section != "" {
		result.Before, result.After = result.Diffs[0].Before, result.Diffs[0].After
	}
	if err = check(); err != nil {
		return empty, err
	}
	id := uuid.New()
	if input.PlanID != nil {
		id = *input.PlanID
	}
	// Bind both the intended change and the admitted values to the single-use receipt.
	data, _ := json.Marshal([]any{"edit/v3", id, path, keys, ops, changes, result})
	item := EditReceipt{Action: "edit", Kind: kind, Name: t.Name, UID: t.UID.String(), Section: strings.Join(keys, ","), BeforeVersion: rv, Managers: result.Managers}
	item.ImageIdentityRisk = result.ImageIdentityRisk
	item.ImageRisks = result.ImageRisks
	for _, diff := range result.Diffs {
		for key, value := range diff.After {
			if diff.Before[key] != value {
				item.Fields = append(item.Fields, diff.Section+"/"+key)
			}
		}
	}
	slices.Sort(item.Fields)
	items, _ := json.Marshal([]any{item})
	record := ResourceSubmission{ID: id, TeamID: t.Team, ActorID: t.Actor, MembershipID: t.Member, Namespace: ns, NamespaceUID: g.UID, Revision: g.Revision, Digest: fmt.Sprintf("%x", sha256.Sum256(data)), Status: "checked", Items: string(items)}
	if input.PlanID == nil {
		if err = e.Store.SavePreflight(ctx, &record); err != nil {
			return empty, err
		}
		result.PlanID = &id
		return result, nil
	}
	if err = e.Store.ClaimPreflight(ctx, record); err != nil {
		return empty, err
	}
	status := "failed"
	if err = check(); err == nil {
		var updated objectMap
		updated, err = c.patchFields(ctx, path, body, false)
		if err == nil {
			version, _ := child(updated, "metadata")["resourceVersion"].(string)
			if !t.matches(updated) || version == "" {
				err = ErrUnavailable
			} else {
				status = "updated"
				item.AfterVersion = version
				result = EditResult{Version: version}
			}
		}
		if errors.Is(err, ErrUnavailable) {
			status = "unknown"
		}
	}
	finish, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer stop()
	items, _ = json.Marshal([]any{item})
	if e.Store.FinishCreation(finish, id, status, string(items)) != nil {
		return empty, ErrUnavailable
	}
	if err != nil {
		return empty, err
	}
	return result, nil
}

// Validate every section before building a single version-guarded patch for the object.
func (c *connection) prepareChanges(ctx context.Context, t EditTarget, obj objectMap, input *EditRequest) ([]string, []operation, error) {
	fields := input.Changes
	if fields == nil {
		fields = []FieldChange{{input.Section, input.Values}}
	} else if input.Section != "" || input.Values != nil || len(fields) == 0 || len(fields) > 32 {
		return nil, nil, ErrKind
	}
	index := sectionIndex(obj)
	var keys []string
	var ops []operation
	for _, field := range fields {
		s, ok := index[field.Section]
		if !ok {
			return nil, nil, ErrKind
		}
		delete(index, field.Section)
		changes, err := s.changes(field.Values)
		if err != nil {
			return nil, nil, err
		}
		if strings.HasPrefix(s.Key, "route:") {
			values := maps.Clone(s.Values)
			maps.Copy(values, field.Values)
			if err = c.checkBackend(ctx, t.Namespace, values); err != nil {
				return nil, nil, err
			}
		}
		keys = append(keys, s.Key)
		ops = append(ops, changes...)
	}
	return keys, ops, nil
}

func (c *connection) patchFields(ctx context.Context, path string, body []byte, dry bool) (objectMap, error) {
	path += "?fieldManager=rock-server&fieldValidation=Strict"
	if dry {
		path += "&dryRun=All"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, c.endpoint+path, bytes.NewReader(body))
	if err != nil {
		return nil, ErrUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+string(c.token))
	req.Header.Set("Content-Type", "application/json-patch+json")
	req.Header.Set("Accept", "application/json")
	res, err := c.client.Do(req)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 401, 403:
		return nil, ErrRBAC
	case 404, 409:
		return nil, ErrChanged
	case 400, 422:
		if !dry {
			return nil, ErrChanged
		}
		return nil, ErrKind
	case 200:
		var obj objectMap
		if json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&obj) == nil {
			return obj, nil
		}
	}
	return nil, ErrUnavailable
}

func (c *connection) checkScale(ctx context.Context, ns, name string) (bool, error) {
	path := "/apis/autoscaling/v2/namespaces/" + ns + "/horizontalpodautoscalers?limit=100"
	next := path
	for range 50 {
		var list struct {
			Metadata struct{ Continue string }
			Items    []struct {
				Spec struct{ ScaleTargetRef struct{ Kind, Name string } }
			}
		}
		if err := c.get(ctx, next, "application/json", &list); err != nil {
			return false, err
		}
		if list.Items == nil {
			return false, ErrUnavailable
		}
		for _, item := range list.Items {
			ref := item.Spec.ScaleTargetRef
			if strings.EqualFold(ref.Kind, "Deployment") && ref.Name == name {
				return true, nil
			}
		}
		if list.Metadata.Continue == "" {
			return false, nil
		}
		next = path + "&continue=" + url.QueryEscape(list.Metadata.Continue)
	}
	return false, ErrLimit
}

func (c *connection) checkBackend(ctx context.Context, ns string, values map[string]string) error {
	var svc objectMap
	err := c.get(ctx, "/api/v1/namespaces/"+ns+"/services/"+values["service"], "application/json", &svc)
	if errors.Is(err, ErrChanged) {
		return ErrBackend
	}
	if err != nil {
		return err
	}
	spec := child(svc, "spec")
	meta := child(svc, "metadata")
	if spec["type"] == "ExternalName" || meta["namespace"] != ns || meta["name"] != values["service"] || meta["deletionTimestamp"] != nil {
		return ErrBackend
	}
	for _, entry := range objects(spec, "ports") {
		port, _ := entry.(objectMap)
		if port["protocol"] == "TCP" && (values["servicePort"] == fieldText(port["port"]) || values["servicePort"] == port["name"]) {
			return nil
		}
	}
	return ErrBackend
}

func imageChangeRisks(templates ...objectMap) []string {
	risks := make(map[string]bool)
	for _, template := range templates {
		pod := child(template, "spec")
		if pod["hostNetwork"] == true || pod["hostPID"] == true || pod["hostIPC"] == true {
			risks["host_namespace"] = true
		}
		if pod["automountServiceAccountToken"] != false {
			risks["service_account_token"] = true
		}
		if sa := fieldText(pod["serviceAccountName"]); sa != "" && sa != "default" {
			risks["custom_service_account"] = true
		}
		for _, entry := range objects(pod, "volumes") {
			vol, _ := entry.(objectMap)
			switch {
			case vol["secret"] != nil:
				risks["secret"] = true
			case vol["persistentVolumeClaim"] != nil:
				risks["pvc"] = true
			case !only(vol, "name emptyDir configMap"):
				risks["other_volume"] = true
			}
			for _, source := range objects(child(vol, "projected"), "sources") {
				projection, _ := source.(objectMap)
				if projection["secret"] != nil {
					risks["secret"] = true
				}
				if projection["serviceAccountToken"] != nil {
					risks["service_account_token"] = true
				}
			}
		}
		for _, entry := range objects(pod, "containers") {
			container, _ := entry.(objectMap)
			sec := child(container, "securityContext")
			if sec["privileged"] == true || sec["allowPrivilegeEscalation"] == true || len(objects(child(sec, "capabilities"), "add")) > 0 {
				risks["extra_privileges"] = true
			}
			for _, entry := range objects(container, "env") {
				env, _ := entry.(objectMap)
				if child(env, "valueFrom")["secretKeyRef"] != nil {
					risks["secret"] = true
				}
			}
			for _, entry := range objects(container, "envFrom") {
				env, _ := entry.(objectMap)
				if env["secretRef"] != nil {
					risks["secret"] = true
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(risks))
}
