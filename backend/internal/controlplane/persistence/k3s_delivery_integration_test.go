package persistence

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/application"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/verification"
)

var errK3sLostSubmission = errors.New("simulate lost write acknowledgement after a real K3s submission")

type k3sDirectStore struct {
	*ProjectCIStore
	dropSubmission bool
	lost           delivery.Lease
}

func (s *k3sDirectStore) RecordDeployment(ctx context.Context, lease delivery.Lease, event delivery.Event, release bool, now time.Time) error {
	if s.dropSubmission && event.Code == "SUBMITTED" {
		s.dropSubmission, s.lost = false, lease
		return errK3sLostSubmission
	}
	return s.ProjectCIStore.RecordDeployment(ctx, lease, event, release, now)
}

type deliveryBrowser func(phase string, binding uuid.UUID)

func newDeliveryBrowser(t *testing.T, ctx context.Context, store *ProjectCIStore, tid, actor uuid.UUID) deliveryBrowser {
	t.Helper()
	if os.Getenv("ROCK_K3S_WEB_SMOKE") != "1" {
		return nil
	}
	password := uuid.NewString()
	hash, err := account.HashPassword(password)
	require.NoError(t, err)
	require.NoError(t, store.EnsureLoginAccount(ctx, actor, hash, time.Now().UTC()))
	return func(phase string, binding uuid.UUID) {
		t.Helper()
		input, err := json.Marshal(map[string]any{"phase": phase, "team": tid, "binding": binding, "password": password, "policies": store.VerificationPolicies})
		require.NoError(t, err)
		cmd := exec.CommandContext(ctx, "go", "test", "-v", "-count=1", "-run", "^TestK3sDeliveryWeb$", "./cmd/controlplane")
		cmd.Dir = "../../.."
		cmd.Env = append(os.Environ(), "ROCK_K3S_WEB_INPUT="+string(input))
		out, err := cmd.CombinedOutput()
		require.NoErrorf(t, err, "browser %s: %s", phase, out)
		require.Contains(t, string(out), "--- PASS: TestK3sDeliveryWeb ")
		t.Logf("browser %s passed against MariaDB and K3s", phase)
	}
}

func exerciseK3sDirect(t *testing.T, ctx context.Context, store *ProjectCIStore, verify projectci.VerificationController, verifier string, app application.Application, r1, r2 application.Release, tid, actor, member uuid.UUID, submit func(uuid.UUID, operation.Type, func(*Repository) error) error, browser deliveryBrowser) {
	t.Helper()
	const namespace = "rock-dev-delivery"
	clock := func() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }
	require.Equal(t, "https://127.0.0.1:6443", os.Getenv("ROCK_K8S_API_URL"))
	ca, err := os.ReadFile(os.Getenv("ROCK_K8S_CA_FILE"))
	require.NoError(t, err)
	writer, err := os.ReadFile(os.Getenv("ROCK_K3S_DELIVERY_WRITER_TOKEN_FILE"))
	require.NoError(t, err)
	defer clear(writer)
	reader, err := os.ReadFile(os.Getenv("ROCK_K3S_DELIVERY_READER_TOKEN_FILE"))
	require.NoError(t, err)
	defer clear(reader)
	cfg := credential.KubeConfig{Endpoint: os.Getenv("ROCK_K8S_API_URL"), CAPEM: string(ca), Version: 1, Namespace: namespace}
	env := credential.DeliveryEnvironment{ID: uuid.NewString(), TeamID: tid.String(), Name: "K3s test", Protection: "test", AccessLevel: "normal"}
	require.NoError(t, store.db.Create(&env).Error)
	target := credential.DeploymentTarget{ID: uuid.NewString(), TeamID: env.TeamID, EnvironmentID: env.ID, Kind: "kubernetes", Name: "K3s local", KubeConfig: cfg}
	require.NoError(t, store.vault.SealTarget(&target, strings.TrimSpace(string(writer))))
	require.NoError(t, store.db.Create(&target).Error)
	setup := delivery.Setup{ApplicationID: app.ID, AppVersion: 1, TargetID: uuid.MustParse(target.ID), EnvironmentID: uuid.MustParse(env.ID), TargetVersion: 1, Resources: delivery.Resources{Replicas: 1, CPUMilli: 50, MemoryMi: 64}}
	identity, err := store.TargetIdentity(ctx, tid, setup)
	require.NoError(t, err)
	binding := uuid.New()
	require.NoError(t, submit(binding, operation.TypeBindingConfigure, func(tx *Repository) error {
		return tx.ConfigureBinding(ctx, binding, tid, uuid.Nil, setup, identity, clock())
	}))
	t.Logf("local target: namespace=%s binding=%s resources=%s-{frontend,backend}", namespace, binding, app.Slug)
	jointConfig := os.Getenv("ROCK_K3S_JOINT_KUBECONFIG")
	if jointConfig != "" {
		allowLocalVerifier(t, ctx, jointConfig, binding)
	}
	execution := &k3sDirectStore{ProjectCIStore: store, dropSubmission: true}
	controller := delivery.Controller{Store: execution}
	deploy := func(in delivery.PlanRequest, wantWrites int, interruptSecond bool) delivery.Deployment {
		t.Helper()
		plan, err := store.PreviewDeployment(ctx, tid, binding, in, clock())
		require.NoError(t, err)
		require.NoError(t, store.InspectPlan(ctx, &plan))
		changes := 0
		for _, c := range plan.Components {
			for _, change := range c.Changes {
				if change.Action == "create" || change.Action == "update" {
					changes++
				}
			}
		}
		require.Equal(t, wantWrites, changes, "preview must match intended writes")
		req := delivery.Request{PlanRequest: in, PlanHash: delivery.Hash(plan), ExpiresAt: plan.ExpiresAt, Reason: "local K3s smoke", RollbackSafety: "reversible"}
		if in.ExpectedGeneration == 0 {
			req.ExitPlan = "remove the isolated test workloads"
		}
		id := uuid.New()
		if browser != nil && (in.RestoreFrom != nil || in.ExpectedGeneration == 1) {
			phase, reason := "release", "Web deploy R2"
			if in.RestoreFrom != nil {
				phase, reason = "rollback", "Web restore R1"
			}
			browser(phase, binding)
			history, err := store.ListDeployments(ctx, tid, binding)
			require.NoError(t, err)
			require.Len(t, history, int(in.ExpectedGeneration)+1)
			require.Equal(t, actor, history[0].ActorID)
			require.Equal(t, in.ReleaseID, history[0].ReleaseID)
			require.Equal(t, in.RestoreFrom, history[0].RestoreFrom)
			require.Equal(t, reason, history[0].Reason)
			id = history[0].ID
		} else {
			require.NoError(t, submit(id, operation.TypeDeploymentRequest, func(tx *Repository) error {
				if err := tx.QueueDeployment(ctx, id, tid, binding, actor, member, req, plan, clock); err != nil {
					return err
				}
				event := testOutbox(id, clock())
				event.EventType, event.AggregateType, event.AggregateID = outbox.EventDeploymentRequested, outbox.AggregateTypeDeployment, id
				return tx.CreateOutbox(ctx, event)
			}))
		}
		queued, events, err := store.DeploymentDetail(ctx, tid, id)
		require.NoError(t, err)
		require.Equal(t, "queued", queued.Status)
		require.Len(t, events, 1)
		interrupted := false
		for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); {
			if err := controller.Once(ctx); errors.Is(err, errK3sLostSubmission) {
				lost := execution.lost
				require.Equal(t, id, lost.Deployment.ID)
				// Advance only the test outbox lease, not the deployment deadline or resource.
				res := store.db.Model(&outboxRow{}).Where("id=? AND lease_token=?", lost.MessageID, lost.Token).Update("lease_until", clock().Add(-time.Second))
				require.NoError(t, res.Error)
				require.EqualValues(t, 1, res.RowsAffected)
				require.ErrorIs(t, store.RecordDeployment(ctx, lost, delivery.Event{Code: "SUBMITTED", Status: "applying"}, true, clock()), projectci.ErrLeaseLost)
				t.Logf("deployment=%s lost first submission acknowledgement; expired lease rejected", id)
				continue
			} else if err != nil {
				require.ErrorIs(t, err, projectci.ErrNoWork)
			}
			d, events, err := store.DeploymentDetail(ctx, tid, id)
			require.NoError(t, err)
			last := events[len(events)-1]
			if interruptSecond && !interrupted && last.Code == "SUBMITTED" {
				require.Equal(t, plan.Components[0].Name, last.Component)
				changeFixtureVersion(t, ctx, cfg, bytes.TrimSpace(writer), binding, plan.Components[1])
				interrupted = true
			}
			if d.Status == "queued" || d.Status == "applying" || d.Status == "observing" {
				time.Sleep(3 * time.Second)
				continue
			}
			t.Logf("generation=%d deployment=%s revision=%d status=%s event=%s", d.Generation, id, plan.Revision, d.Status, last.Code)
			if interruptSecond {
				require.True(t, interrupted)
				require.Equal(t, "failed", d.Status)
				require.Equal(t, "RESOURCE_CHANGED", last.Code, "%+v", events)
				require.Equal(t, plan.Components[1].Name, last.Component)
				require.Equal(t, "Deployment", last.Kind)
				wantWrites = 1
			} else {
				require.Equal(t, "ROLLOUT_READY", last.Code, "%+v", events)
			}
			writes := 0
			for _, event := range events {
				if event.Code == "WRITE_INTENT" {
					writes++
				}
			}
			require.Equal(t, wantWrites, writes)
			return d
		}
		t.Fatalf("local rollout did not converge: deployment=%s; inspect workloads for binding %s", id, binding)
		return delivery.Deployment{}
	}
	observeTarget := func(d delivery.Deployment, release application.Release, cfg credential.KubeConfig, reader []byte) delivery.RuntimeState {
		t.Helper()
		plan, err := d.FrozenPlan()
		require.NoError(t, err)
		for deadline := time.Now().Add(25 * time.Second); ; {
			state, err := plan.Observe(ctx, cfg, bytes.TrimSpace(reader))
			require.NoError(t, err)
			require.NoError(t, store.saveObservation(ctx, d, clock(), state))
			if state.Health != "progressing" {
				break
			}
			require.True(t, time.Now().Before(deadline), "runtime did not converge after rollout")
			time.Sleep(time.Second)
		}
		items, err := store.RuntimeOverview(ctx, tid, d.BindingID, clock())
		require.NoError(t, err)
		require.Len(t, items, 1)
		require.Equal(t, &release.ID, items[0].ReleaseID)
		got := items[0].Runtime
		require.Equal(t, "healthy", got.Health, "%+v", got)
		require.Len(t, got.Components, 2)
		for i, c := range got.Components {
			require.Equal(t, release.Components[i].Image, c.Image)
			require.Len(t, c.Instances, 1)
			require.True(t, strings.HasSuffix(c.Image, "@"+c.Instances[0].Digest), "%+v", c.Instances[0])
			t.Logf("namespace=%s generation=%d component=%s pod=%s digest=%s", cfg.Namespace, d.Generation, c.Name, c.Instances[0].UID, c.Instances[0].Digest)
		}
		return got
	}
	observe := func(d delivery.Deployment, release application.Release) delivery.RuntimeState {
		return observeTarget(d, release, cfg, reader)
	}
	first := deploy(delivery.PlanRequest{ReleaseID: r1.ID, ConfigVersion: 1}, 4, false)
	require.False(t, execution.dropSubmission, "the write acknowledgement failure was not exercised")
	initial := observe(first, r1)
	second := deploy(delivery.PlanRequest{ReleaseID: r2.ID, ConfigVersion: 1, ExpectedGeneration: first.Generation}, 1, false)
	updated := observe(second, r2)
	require.NotEqual(t, initial.Components[0].Instances[0].UID, updated.Components[0].Instances[0].UID)
	require.Equal(t, initial.Components[1].Instances[0].UID, updated.Components[1].Instances[0].UID)
	logs, err := store.RuntimeLogs(ctx, tid, binding, updated.Components[0].Instances[0].UID, actor)
	require.NoError(t, err)
	require.Contains(t, logs, "fixture listening on :8080")
	_, err = store.RuntimeLogs(ctx, tid, binding, initial.Components[0].Instances[0].UID, actor)
	require.ErrorIs(t, err, delivery.ErrConflict, "the replaced instance must not resolve to the new Pod")
	baseline := second
	if jointConfig != "" {
		store.VerificationPolicies[verification.BindingKey(binding)] = verification.Policy{TeamID: tid, BindingID: &binding, Version: 1, Verifier: verifier, ValidHours: 1}
		id := uuid.New()
		if browser != nil {
			browser("joint", binding)
			joint, err := store.DeploymentVerification(ctx, tid, second.ID, clock())
			require.NoError(t, err)
			require.NotNil(t, joint.Latest)
			require.Equal(t, "pending", joint.Latest.Status)
			require.Equal(t, actor.String(), joint.Latest.RequestedBy)
			require.Equal(t, second.PlanHash, joint.Latest.PlanHash)
			id = uuid.MustParse(joint.Latest.ID)
		} else {
			require.NoError(t, submit(id, operation.TypeDeploymentVerify, func(tx *Repository) error {
				return tx.QueueDeploymentVerification(ctx, id, tid, second.ID, actor, member, 1, clock())
			}))
		}
		for deadline := time.Now().Add(60 * time.Second); ; {
			require.True(t, time.Now().Before(deadline), "joint verification did not finish")
			if err := verify.Once(ctx); err != nil {
				require.ErrorIs(t, err, projectci.ErrNoWork)
			}
			proof, err := store.FindVerification(ctx, tid, id)
			require.NoError(t, err)
			if proof.Status == "running" || proof.Status == "pending" {
				time.Sleep(2 * time.Second)
				continue
			}
			require.Equal(t, "passed", proof.Status, "workflow=%s reason=%s", proof.WorkflowName, proof.Reason)
			require.Equal(t, second.PlanHash, proof.PlanHash)
			joint, err := store.DeploymentVerification(ctx, tid, second.ID, clock())
			require.NoError(t, err)
			require.True(t, joint.Valid, "%+v", joint)
			t.Logf("R2 joint verification: workflow=%s UID=%s plan=%s", proof.WorkflowName, proof.WorkflowUID, proof.PlanHash)
			break
		}
		protectedEnv := credential.DeliveryEnvironment{ID: uuid.NewString(), TeamID: tid.String(), Name: "Production preview only", Protection: "production", AccessLevel: "approval"}
		require.NoError(t, store.db.Create(&protectedEnv).Error)
		protected := credential.DeploymentTarget{ID: uuid.NewString(), TeamID: tid.String(), EnvironmentID: protectedEnv.ID, Kind: "kubernetes", Name: "No network target", Ciphertext: []byte{}, KubeConfig: credential.KubeConfig{Endpoint: "https://unreachable.invalid", Namespace: "production", Version: 1}}
		require.NoError(t, store.db.Create(&protected).Error)
		promotion := delivery.PromotionRequest{TargetID: uuid.MustParse(protected.ID), TargetVersion: 1, Resources: setup.Resources}
		promotion.Replicas = 2
		preview, err := store.PreviewPromotion(ctx, tid, second.ID, promotion, clock())
		require.NoError(t, err)
		require.Equal(t, []string{"PRODUCTION_DISABLED"}, preview.Blockers)
		require.NotEqual(t, preview.Source.Replicas, preview.Target.Replicas)
		for i, component := range preview.Components {
			require.Equal(t, r2.Components[i].Image, component.Image)
		}
		// SQLite serializes command writers. MariaDB exercises concurrent row locks separately.
		if store.db.Dialector.Name() == "sqlite" {
			sqlDB, err := store.db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
		}
		exerciseApprovals(t, store.Repository, second, promotion, actor, member, clock())
		var staged delivery.Deployment
		if ns := os.Getenv("ROCK_K3S_STAGING_NAMESPACE"); ns != "" {
			stage := cfg
			stage.Namespace = ns
			staged = deployK3sStaging(t, ctx, store, stage, second, actor, member)
			stageReader, err := os.ReadFile(os.Getenv("ROCK_K3S_STAGING_READER_TOKEN_FILE"))
			require.NoError(t, err)
			defer clear(stageReader)
			result := observeTarget(staged, r2, stage, stageReader)
			current := observe(second, r2)
			for i, component := range current.Components {
				require.Equal(t, updated.Components[i].Instances[0].UID, component.Instances[0].UID)
				require.NotEqual(t, component.Instances[0].UID, result.Components[i].Instances[0].UID)
			}
			logs, err := store.RuntimeLogs(ctx, tid, staged.BindingID, result.Components[0].Instances[0].UID, actor)
			require.NoError(t, err)
			require.Contains(t, logs, "fixture listening on :8080")
		}
		// Point only the disposable observation config at an unreachable loopback endpoint.
		offline := target
		offline.Endpoint = "https://127.0.0.1:1"
		require.NoError(t, store.vault.SealTarget(&offline, strings.TrimSpace(string(writer))))
		connection := func(target credential.DeploymentTarget) {
			require.NoError(t, store.db.Model(&target).Updates(map[string]any{"endpoint": target.Endpoint, "ciphertext": target.Ciphertext}).Error)
		}
		connection(offline)
		miss := store.observe(ctx, second)
		connection(target)
		require.Equal(t, "UNREACHABLE", miss.Error)
		require.NoError(t, store.saveObservation(ctx, second, clock(), miss))
		preview, err = store.PreviewPromotion(ctx, tid, second.ID, promotion, clock())
		require.NoError(t, err)
		require.Contains(t, preview.Blockers, "SOURCE_NOT_HEALTHY")
		observe(second, r2)
		preview, err = store.PreviewPromotion(ctx, tid, second.ID, promotion, clock())
		require.NoError(t, err)
		require.Contains(t, preview.Blockers, "JOINT_VERIFICATION_REQUIRED", "reconnect must not revive the old joint evidence")
		if staged.ID != uuid.Nil {
			require.ErrorIs(t, store.authorizedDeployment(ctx, staged, clock()), delivery.ErrConflict)
			state := store.observe(ctx, staged)
			require.Empty(t, state.Error)
			require.Equal(t, "healthy", state.Health)
			t.Log("staging remained observable after source evidence expired; further writes rejected")
		}
		t.Log("R2 production stayed disabled; observation outage invalidated joint evidence after reconnection")

		// A new CPU limit requires both Deployments to roll. Interrupt the second
		// after the first write, then rebuild the original config from history.
		setup.ExpectedVersion, setup.CPUMilli = 1, 60
		configID := uuid.New()
		require.NoError(t, submit(configID, operation.TypeBindingConfigure, func(tx *Repository) error {
			return tx.ConfigureBinding(ctx, configID, tid, binding, setup, identity, clock())
		}))
		baseline = deploy(delivery.PlanRequest{ReleaseID: r2.ID, ConfigVersion: 2, ExpectedGeneration: second.Generation}, 2, true)
		partial, err := baseline.FrozenPlan()
		require.NoError(t, err)
		for deadline := time.Now().Add(time.Minute); ; {
			require.NoError(t, store.InspectPlan(ctx, &partial))
			firstChange, secondChange := partial.Components[0].Changes[0], partial.Components[1].Changes[0]
			require.Equal(t, baseline.ID.String(), firstChange.LastDeployment)
			require.Equal(t, "unchanged", firstChange.Action)
			require.NotEqual(t, baseline.ID.String(), secondChange.LastDeployment)
			require.Equal(t, "update", secondChange.Action)
			if firstChange.Ready && secondChange.Ready {
				break
			}
			require.True(t, time.Now().Before(deadline), "partially applied configuration did not settle")
			time.Sleep(time.Second)
		}
	}
	recovered := deploy(delivery.PlanRequest{ReleaseID: r1.ID, ConfigVersion: baseline.ConfigVersion, ExpectedGeneration: baseline.Generation, RestoreFrom: &first.ID}, 1, false)
	final := observe(recovered, r1)
	if browser != nil {
		browser("recovered", binding)
	}
	require.Equal(t, initial.Components[1].Instances[0].UID, final.Components[1].Instances[0].UID)
	require.Equal(t, &first.ID, recovered.RestoreFrom)
	if jointConfig != "" {
		require.Equal(t, 3, recovered.ConfigVersion)
		original, err := first.FrozenPlan()
		require.NoError(t, err)
		restored, err := recovered.FrozenPlan()
		require.NoError(t, err)
		require.Equal(t, original.Resources, restored.Resources)
		failed, _, err := store.DeploymentDetail(ctx, tid, baseline.ID)
		require.NoError(t, err)
		require.Equal(t, "failed", failed.Status)
		require.Equal(t, baseline.PlanHash, failed.PlanHash)
	}
}

func deployK3sStaging(t *testing.T, ctx context.Context, store *ProjectCIStore, cfg credential.KubeConfig, source delivery.Deployment, actor, member uuid.UUID) delivery.Deployment {
	t.Helper()
	require.Regexp(t, `^rock-drill-stage-[a-z0-9]{5}$`, cfg.Namespace)
	uid, err := localKubectl(ctx, os.Getenv("ROCK_K3S_JOINT_KUBECONFIG"), "get", "namespace", cfg.Namespace, "-o", `jsonpath={.metadata.uid}`).Output()
	require.NoError(t, err)
	require.NotEmpty(t, uid)
	require.Equal(t, os.Getenv("ROCK_K3S_STAGING_UID"), string(uid))
	writer, err := os.ReadFile(os.Getenv("ROCK_K3S_STAGING_WRITER_TOKEN_FILE"))
	require.NoError(t, err)
	defer clear(writer)
	d, _ := queueStagingPromotion(t, ctx, store.Repository, source, actor, member, time.Now().UTC().Truncate(time.Microsecond), store, cfg, strings.TrimSpace(string(writer)))
	controller := delivery.Controller{Store: store}
	for deadline := time.Now().Add(time.Minute); ; {
		if err := controller.Once(ctx); err != nil {
			require.ErrorIs(t, err, projectci.ErrNoWork)
		}
		current, events, err := store.DeploymentDetail(ctx, d.TeamID, d.ID)
		require.NoError(t, err)
		last := events[len(events)-1]
		if current.Status == "succeeded" {
			require.Equal(t, "ROLLOUT_READY", last.Code)
			writes := 0
			for _, event := range events {
				if event.Code == "WRITE_INTENT" {
					writes++
				}
			}
			require.Equal(t, 4, writes)
			plan, err := current.FrozenPlan()
			require.NoError(t, err)
			require.True(t, plan.ApprovedStaging())
			t.Logf("staging approval=%s deployment=%s release=%s writes=%d", plan.Approval.ID, d.ID, current.ReleaseID, writes)
			return current
		}
		require.Contains(t, []string{"queued", "applying", "observing"}, current.Status, "staging event=%s", last.Code)
		require.True(t, time.Now().Before(deadline), "staging timed out at %s", last.Code)
		time.Sleep(2 * time.Second)
	}
}

func changeFixtureVersion(t *testing.T, ctx context.Context, cfg credential.KubeConfig, token []byte, binding uuid.UUID, component delivery.PlannedComponent) {
	t.Helper()
	require.Equal(t, "rock-dev-delivery", cfg.Namespace)
	require.True(t, strings.HasPrefix(component.Name, "rock-drill-"))
	change := component.Changes[0]
	require.Equal(t, "Deployment", change.Kind)
	patch, err := json.Marshal([]map[string]string{
		{"op": "test", "path": "/metadata/uid", "value": change.UID},
		{"op": "test", "path": "/metadata/labels/rock.dev~1binding-id", "value": binding.String()},
		{"op": "add", "path": "/metadata/labels/rock.dev~1drill-conflict", "value": "true"},
	})
	require.NoError(t, err)
	client, err := cfg.Client()
	require.NoError(t, err)
	defer client.CloseIdleConnections()
	url := cfg.Endpoint + "/apis/apps/v1/namespaces/" + cfg.Namespace + "/deployments/" + component.Name
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, url, bytes.NewReader(patch))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+string(token))
	req.Header.Set("Content-Type", "application/json-patch+json")
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
}

func localKubectl(ctx context.Context, config string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "kubectl", append([]string{"--kubeconfig", config, "--request-timeout=10s"}, args...)...)
}

func checkLocalDeliveryCluster(t *testing.T, ctx context.Context, config string) {
	t.Helper()
	endpoint, err := localKubectl(ctx, config, "config", "view", "--minify", "-o", "jsonpath={.clusters[0].cluster.server}").Output()
	require.NoError(t, err)
	require.Equal(t, "https://127.0.0.1:6443", string(endpoint))
	for _, args := range [][]string{
		{"wait", "--timeout=0s", "--for=condition=DiskPressure=false", "nodes", "--all"},
		{"wait", "--timeout=0s", "--for=condition=Ready", "nodes", "--all"},
		{"wait", "--timeout=0s", "--for=condition=Available", "-n", "rock-dev-ci", "deployment/argo-server", "deployment/workflow-controller", "deployment/rock-dev-registry"},
	} {
		out, err := localKubectl(ctx, config, args...).CombinedOutput()
		require.NoErrorf(t, err, "local K3s preflight failed before submitting CI: kubectl %s: %s", strings.Join(args, " "), out)
	}
}

func allowLocalVerifier(t *testing.T, ctx context.Context, config string, binding uuid.UUID) {
	t.Helper()
	kube := func(ctx context.Context, args ...string) *exec.Cmd {
		return localKubectl(ctx, config, append([]string{"-n", "rock-dev-delivery"}, args...)...)
	}
	endpoint, err := kube(ctx, "config", "view", "--minify", "-o", "jsonpath={.clusters[0].cluster.server}").Output()
	require.NoError(t, err)
	require.Equal(t, "https://127.0.0.1:6443", string(endpoint))
	for _, namespace := range []string{"rock-dev-ci", "rock-dev-delivery"} {
		owner, err := kube(ctx, "get", "namespace", namespace, "-o", `jsonpath={.metadata.labels.rock\.dev/purpose}`).Output()
		require.NoError(t, err)
		require.Equal(t, "local-k3s-development", string(owner))
	}
	name := "rock-drill-" + binding.String()
	policy := fmt.Sprintf(`{"apiVersion":"networking.k8s.io/v1","kind":"NetworkPolicy","metadata":{"name":%q,"namespace":"rock-dev-delivery"},"spec":{"podSelector":{"matchLabels":{"rock.dev/binding-id":%q}},"policyTypes":["Ingress"],"ingress":[{"from":[{"namespaceSelector":{"matchLabels":{"kubernetes.io/metadata.name":"rock-dev-ci"}},"podSelector":{"matchExpressions":[{"key":"workflows.argoproj.io/workflow","operator":"Exists"}]}}],"ports":[{"protocol":"TCP","port":8080}]}]}}`, name, binding.String())
	cmd := kube(ctx, "create", "-f", "-")
	cmd.Stdin = strings.NewReader(policy)
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		output, err := kube(ctx, "delete", "networkpolicy", name, "--ignore-not-found").CombinedOutput()
		if err != nil {
			t.Errorf("delete temporary verifier policy %s: %v %s", name, err, output)
		}
		if os.Getenv("ROCK_K3S_KEEP_DELIVERY") != "1" {
			output, err := kube(ctx, "delete", "deployment,service", "-l", "rock.dev/binding-id="+binding.String(), "--ignore-not-found").CombinedOutput()
			if err != nil {
				t.Errorf("clean up delivery fixture %s: %v %s", binding, err, output)
			}
		}
	})
}
