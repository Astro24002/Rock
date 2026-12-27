package resources

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEditSections(t *testing.T) {
	for _, tc := range []struct{ source, section, key, value, expected string }{
		{`{"kind":"Deployment","spec":{"replicas":1}}`, "replicas", "replicas", "0", `[{"op":"add","path":"/spec/replicas","value":0}]`},
		{`{"kind":"Deployment","spec":{"template":{"spec":{"containers":[{"name":"sidecar"},{"name":"app","resources":{"limits":{"cpu":"1","example.com/gpu":"1"}}}]}}}}`, "resources:app", "limits.cpu", "", `[{"op":"remove","path":"/spec/template/spec/containers/1/resources/limits/cpu"}]`},
		{`{"kind":"Deployment","spec":{"template":{"spec":{"containers":[{"name":"app","resources":{}}]}}}}`, "resources:app", "requests.memory", "128Mi", `[{"op":"add","path":"/spec/template/spec/containers/0/resources/requests","value":{}},{"op":"add","path":"/spec/template/spec/containers/0/resources/requests/memory","value":"128Mi"}]`},
		{`{"kind":"Service","spec":{"type":"ClusterIP","ports":[{}, {"port":80,"targetPort":8000}]}}`, "port:1", "targetPort", "web", `[{"op":"add","path":"/spec/ports/1/targetPort","value":"web"}]`},
		{`{"kind":"Ingress","spec":{"rules":[{}, {"http":{"paths":[{}, {"backend":{"service":{"name":"api","port":{"number":80}}}}]}}]}}`, "route:1:1", "servicePort", "http", `[{"op":"add","path":"/spec/rules/1/http/paths/1/backend/service/port","value":{"name":"http"}}]`},
	} {
		var obj objectMap
		require.NoError(t, json.Unmarshal([]byte(tc.source), &obj))
		section, ok := sectionIndex(obj)[tc.section]
		require.True(t, ok)
		ops, err := section.changes(map[string]string{tc.key: tc.value})
		require.NoError(t, err)
		data, _ := json.Marshal(ops)
		require.JSONEq(t, tc.expected, string(data))
		_, err = section.changes(map[string]string{tc.key: tc.value, "/metadata/labels": "evil"})
		require.ErrorIs(t, err, ErrKind)
		_, err = section.changes(section.Values)
		require.ErrorIs(t, err, ErrNoChange)
	}
	require.Empty(t, editSections(objectMap{"kind": "Secret"}))
	require.Empty(t, editSections(objectMap{"kind": "Service", "spec": objectMap{"type": "NodePort", "ports": []any{objectMap{}}}}))
	var result EditResult
	result.detectManagers(objectMap{"name": "rock-server", "annotations": objectMap{"argocd.argoproj.io/tracking-id": "apps"}, "ownerReferences": []any{objectMap{}}})
	result.detectManagers(objectMap{"labels": objectMap{"rock.dev/binding-id": "managed", "app.kubernetes.io/managed-by": "Helm"}})
	require.Equal(t, []string{"Rock", "Argo CD", "ownerReferences", "Rock Delivery", "Helm"}, result.Managers)
}

func TestImageChangeRisks(t *testing.T) {
	const repo = "registry.example:5000/dev/web"
	before := repo + ":old@sha256:" + strings.Repeat("a", 64)
	require.False(t, imageSourceChanged(before, repo+":new"))
	require.False(t, imageSourceChanged(before, repo+"@sha256:"+strings.Repeat("b", 64)))
	require.True(t, imageSourceChanged(before, "registry.example:5001/dev/web:new"))
	require.True(t, imageSourceChanged(before, "registry.example:5000/dev/api:new"))
	template := func(spec objectMap) objectMap { return objectMap{"spec": spec} }
	require.Empty(t, imageChangeRisks(template(objectMap{"automountServiceAccountToken": false})))
	original := template(objectMap{
		"hostNetwork": true, "serviceAccountName": "custom",
		"containers": []any{objectMap{
			"securityContext": objectMap{"privileged": true},
			"envFrom":         []any{objectMap{"secretRef": objectMap{}}},
		}},
	})
	admitted := template(objectMap{
		"volumes": []any{objectMap{"persistentVolumeClaim": objectMap{}}, objectMap{"hostPath": objectMap{}}},
	})
	require.Equal(t, []string{"custom_service_account", "extra_privileges", "host_namespace", "other_volume", "pvc", "secret", "service_account_token"}, imageChangeRisks(original, admitted))
}

func TestImageTagRequiresIndependentConfirmation(t *testing.T) {
	var writes atomic.Int32
	var rewrite, inject atomic.Bool
	r := testAPIReader(t, func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == nsPath {
			io.WriteString(w, activeNS)
			return
		}
		image := "app:v1"
		if req.Method == http.MethodPatch {
			image = "app:v2"
			if rewrite.Load() {
				image = "other/app:v2"
			}
			if req.URL.Query().Get("dryRun") != "All" {
				writes.Add(1)
			}
		}
		pod := objectMap{
			"volumes": []any{objectMap{"persistentVolumeClaim": objectMap{"claimName": "private-storage"}}},
			"containers": []any{objectMap{"name": "web", "image": image,
				"env": []any{objectMap{"valueFrom": objectMap{"secretKeyRef": objectMap{"name": "private-key"}}}},
			}},
		}
		if inject.Load() && req.Method == http.MethodPatch {
			pod["hostPID"] = true
		}
		json.NewEncoder(w).Encode(objectMap{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": objectMap{"namespace": "dev", "uid": podUID, "name": "api", "resourceVersion": "22"}, "spec": objectMap{"template": objectMap{"spec": pod}}})
	})
	store := &editReceipts{claimed: true}
	store.grant = Grant{Team: testTeam, Namespace: "dev", UID: uuid.MustParse(nsUID), Revision: uuid.New()}
	target := EditTarget{testTeam, uuid.New(), uuid.New(), uuid.MustParse(podUID), "dev", "deployments", "api"}
	edit := Editor{Reader: r, Store: store}
	input := &EditRequest{Version: "22", Section: "image:web", Values: map[string]string{"image": "app:v2"}}
	run := func() (EditResult, error) { return edit.Edit(t.Context(), target, input, func() error { return nil }) }
	preview, err := run()
	require.NoError(t, err)
	require.True(t, preview.ImageIdentityRisk)
	require.Equal(t, []string{"pvc", "secret", "service_account_token"}, preview.ImageRisks)
	require.NotContains(t, store.saved.Items, "private-")
	require.Contains(t, store.saved.Items, "image_risks")
	input.PlanID = preview.PlanID
	input.Acknowledge = true
	_, err = run()
	require.ErrorIs(t, err, ErrImageConfirmation)
	input.AcknowledgeImage = true
	rewrite.Store(true)
	_, err = run()
	require.ErrorIs(t, err, ErrPlan)
	rewrite.Store(false)
	inject.Store(true)
	_, err = run()
	require.ErrorIs(t, err, ErrPlan)
	require.Zero(t, writes.Load())
	inject.Store(false)
	_, err = run()
	require.NoError(t, err)
	require.Equal(t, int32(1), writes.Load())
	rewrite.Store(true)
	input.PlanID = nil
	input.Values["image"] = "other/app:v2"
	preview, err = run()
	require.NoError(t, err)
	require.Contains(t, preview.ImageRisks, "image_source")
	input.PlanID = preview.PlanID
	_, err = run()
	require.NoError(t, err)
	require.Equal(t, int32(2), writes.Load())
}

type editReceipts struct {
	testSubmissions
	saved   ResourceSubmission
	claimed bool
}

func (s *editReceipts) DeliveryClaimed(context.Context, string, string, string) (bool, error) {
	return s.claimed, nil
}
func (s *editReceipts) SavePreflight(_ context.Context, r *ResourceSubmission) error {
	s.saved = *r
	return nil
}
func (s *editReceipts) ClaimPreflight(_ context.Context, r ResourceSubmission) error {
	if s.saved != r {
		return ErrPlan
	}
	s.saved = ResourceSubmission{}
	return nil
}

func TestEditCombinesSectionsOnlyWithinOneObject(t *testing.T) {
	var obj objectMap
	require.NoError(t, json.Unmarshal([]byte(`{"kind":"Deployment","spec":{"template":{"spec":{"automountServiceAccountToken":false,"containers":[{"name":"web","image":"app:v1","resources":{"requests":{"cpu":"50m"}}}]}}}}`), &obj))
	image := FieldChange{Section: "image:web", Values: map[string]string{"image": "app:v2"}}
	cpu := FieldChange{Section: "resources:web", Values: map[string]string{"requests.cpu": "100m"}}
	c := &connection{}
	run := func(input EditRequest) ([]string, []operation, error) {
		return c.prepareChanges(t.Context(), EditTarget{Collection: "deployments"}, obj, &input)
	}
	keys, ops, err := run(EditRequest{Changes: []FieldChange{image, cpu}})
	require.NoError(t, err)
	require.Equal(t, []string{"image:web", "resources:web"}, keys)
	require.Equal(t, []operation{{"add", "/spec/template/spec/containers/0/image", "app:v2"}, {"add", "/spec/template/spec/containers/0/resources/requests/cpu", "100m"}}, ops)
	for _, input := range []EditRequest{
		{Changes: []FieldChange{image, image}},
		{Changes: []FieldChange{image, {Section: "port:0", Values: map[string]string{"port": "80"}}}},
		{Changes: []FieldChange{image, {Section: "resources:web", Values: map[string]string{"image": "other"}}}},
		{Changes: []FieldChange{cpu}, Section: image.Section, Values: image.Values},
		{Changes: make([]FieldChange, 33)},
	} {
		_, ops, err := run(input)
		require.ErrorIs(t, err, ErrKind)
		require.Nil(t, ops)
	}
}

func TestEditRequiresMatchingSingleUseReceipt(t *testing.T) {
	var writes atomic.Int32
	var scaled atomic.Bool
	r := testAPIReader(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case nsPath:
			io.WriteString(w, activeNS)
			return
		case "/apis/autoscaling/v2/namespaces/dev/horizontalpodautoscalers":
			if scaled.Load() {
				io.WriteString(w, `{"items":[{"spec":{"scaleTargetRef":{"kind":"Deployment","name":"api"}}}]}`)
			} else {
				io.WriteString(w, `{"items":[]}`)
			}
			return
		case "/apis/apps/v1/namespaces/dev/deployments/api":
		default:
			t.Errorf("unexpected request %s", req.URL)
			w.WriteHeader(403)
			return
		}
		var value any = 1
		rv := "22"
		if req.Method == "PATCH" {
			assert.Equal(t, "application/json-patch+json", req.Header.Get("Content-Type"))
			var ops []operation
			if !assert.NoError(t, json.NewDecoder(req.Body).Decode(&ops)) || !assert.Len(t, ops, 3) {
				return
			}
			assert.Equal(t, operation{"test", "/metadata/uid", podUID}, ops[0])
			assert.Equal(t, operation{"test", "/metadata/resourceVersion", "22"}, ops[1])
			value = ops[2].Value
			if req.URL.Query().Get("dryRun") != "All" {
				writes.Add(1)
				rv = "23"
			}
		}
		json.NewEncoder(w).Encode(objectMap{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": objectMap{"namespace": "dev", "uid": podUID, "name": "api", "resourceVersion": rv, "annotations": objectMap{"key": "private-marker"}}, "spec": objectMap{"replicas": value}})
	})
	store := &editReceipts{}
	store.grant = Grant{Team: testTeam, Namespace: "dev", UID: uuid.MustParse(nsUID), Revision: uuid.New()}
	target := EditTarget{testTeam, uuid.New(), uuid.New(), uuid.MustParse(podUID), "dev", "deployments", "api"}
	edit := Editor{Reader: r, Store: store}
	input := &EditRequest{Version: "21", Section: "replicas", Values: map[string]string{"replicas": "2"}}
	run := func() (EditResult, error) { return edit.Edit(t.Context(), target, input, func() error { return nil }) }
	_, err := run()
	require.ErrorIs(t, err, ErrChanged)
	input.Version = "22"
	scaled.Store(true)
	store.claimed = true
	live, err := edit.Edit(t.Context(), target, nil, func() error { return nil })
	require.NoError(t, err)
	require.Equal(t, []string{"Rock Delivery"}, live.Managers)
	risk, err := run()
	require.NoError(t, err)
	require.Equal(t, []string{"Rock Delivery", "HPA"}, risk.Managers)
	input.PlanID = risk.PlanID
	_, err = run()
	require.ErrorIs(t, err, ErrUnconfirmed)
	input.Acknowledge = true
	scaled.Store(false)
	_, err = run()
	require.ErrorIs(t, err, ErrPlan)
	require.Zero(t, writes.Load())
	input.PlanID = nil
	preview, err := run()
	require.NoError(t, err)
	require.NotNil(t, preview.PlanID)
	require.Equal(t, "1", preview.Before["replicas"])
	require.Equal(t, "2", preview.After["replicas"])
	input.PlanID = preview.PlanID
	input.Values["replicas"] = "3"
	_, err = run()
	require.ErrorIs(t, err, ErrPlan)
	input.Values["replicas"] = "2"
	actor := target.Actor
	target.Actor = uuid.New()
	_, err = run()
	require.ErrorIs(t, err, ErrPlan)
	require.Zero(t, writes.Load())
	target.Actor = actor
	updated, err := run()
	require.NoError(t, err)
	require.Equal(t, "23", updated.Version)
	require.Equal(t, "updated", store.status)
	require.NotContains(t, store.items, "private-marker")
	require.Contains(t, store.items, `"fields":["replicas/replicas"]`)
	require.Contains(t, store.items, `"afterVersion":"23"`)
	require.Contains(t, store.items, `"managers":["Rock Delivery"]`)
	_, err = run()
	require.ErrorIs(t, err, ErrPlan)
	require.EqualValues(t, 1, writes.Load())
}
