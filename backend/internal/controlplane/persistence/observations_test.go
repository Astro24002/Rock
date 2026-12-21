package persistence

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
)

func exercisePromotion(t *testing.T, r *Repository, d delivery.Deployment, now time.Time, image string) {
	ctx := context.Background()
	env := credential.DeliveryEnvironment{ID: uuid.NewString(), TeamID: d.TeamID.String(), Name: "prod", Protection: "production", AccessLevel: "approval"}
	require.NoError(t, r.db.Create(&env).Error)
	target := credential.DeploymentTarget{ID: uuid.NewString(), TeamID: env.TeamID, EnvironmentID: env.ID, Kind: "kubernetes", Name: "prod-fixture", Ciphertext: []byte{}, KubeConfig: credential.KubeConfig{Endpoint: "https://unreachable.invalid", Namespace: "prod", Version: 2}}
	require.NoError(t, r.db.Create(&target).Error)
	req := delivery.PromotionRequest{TargetID: uuid.MustParse(target.ID), TargetVersion: 2, Resources: delivery.Resources{Replicas: 5, CPUMilli: 1000, MemoryMi: 1024}}
	when := now.Add(5 * time.Minute)
	check := func(at time.Time) delivery.PromotionPreview {
		p, err := r.PreviewPromotion(ctx, d.TeamID, d.ID, req, at)
		require.NoError(t, err)
		require.Contains(t, p.Blockers, "JOINT_VERIFICATION_REQUIRED")
		require.Contains(t, p.Blockers, "PRODUCTION_DISABLED")
		return p
	}
	require.Contains(t, check(when).Blockers, "SOURCE_NOT_SUCCEEDED")
	require.NoError(t, r.db.Model(&d).UpdateColumn("status", "succeeded").Error)
	p := check(when)
	require.Len(t, p.Blockers, 2)
	require.Equal(t, 3, p.Source.Replicas)
	require.Equal(t, 5, p.Target.Replicas)
	require.Equal(t, d.ReleaseID, p.ReleaseID)
	require.Equal(t, image, p.Components[0].Image)
	require.Empty(t, p.Components[0].Changes)
	exerciseJointVerification(t, r, d, req, when)
	require.Contains(t, check(when.Add(2*time.Minute)).Blockers, "SOURCE_NOT_HEALTHY")
	require.Contains(t, check(when.Add(365*24*time.Hour)).Blockers, "PROJECT_EVIDENCE_INVALID")
	when = when.Add(5 * time.Second)
	require.NoError(t, r.saveObservation(ctx, d, when, delivery.RuntimeState{Health: "drifted"}))
	require.Contains(t, check(when).Blockers, "SOURCE_DRIFTED")
	_, err := r.PreviewPromotion(ctx, uuid.New(), d.ID, req, when)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	req.TargetVersion++
	_, err = r.PreviewPromotion(ctx, d.TeamID, d.ID, req, when)
	require.ErrorIs(t, err, delivery.ErrConflict)
}

func exerciseRuntimeHistory(t *testing.T, r *Repository, d delivery.Deployment, now time.Time) {
	ctx := context.Background()
	read := func(at time.Time) delivery.RuntimeState {
		items, err := r.RuntimeOverview(ctx, d.TeamID, d.BindingID, at)
		require.NoError(t, err)
		require.Len(t, items, 1)
		require.Equal(t, d.ID, *items[0].DeploymentID)
		return items[0].Runtime
	}
	require.Equal(t, "unknown", read(now).Health)
	sample := delivery.RuntimeState{Health: "healthy", Components: []delivery.RuntimeComponent{{Name: "api", Desired: 2, Ready: 2}}}
	require.NoError(t, r.saveObservation(ctx, d, now, sample))
	require.Equal(t, "healthy", read(now).Health)
	require.Equal(t, "STALE", read(now.Add(90*time.Second)).Error)
	require.NoError(t, r.saveObservation(ctx, d, now.Add(time.Minute), delivery.RuntimeState{Error: "UNREACHABLE"}))
	require.NoError(t, r.saveObservation(ctx, d, now.Add(time.Second), sample))
	offline := read(now.Add(time.Minute))
	require.Equal(t, "unknown", offline.Health)
	require.Equal(t, "UNREACHABLE", offline.Error)
	require.Len(t, offline.Components, 1)
	require.NoError(t, r.saveObservation(ctx, d, now.Add(2*time.Minute), sample))
	require.NoError(t, r.saveObservation(ctx, d, now.Add(4*time.Minute), sample))
	events, err := r.RuntimeEvents(ctx, d.TeamID, d.BindingID)
	require.NoError(t, err)
	require.Len(t, events, 5)
	require.Equal(t, "STALE", events[1].Reason)
	require.True(t, events[1].HasSnapshot)
	require.Empty(t, events[1].Snapshot)
	event, err := r.RuntimeEventDetail(ctx, d.TeamID, d.BindingID, events[1].ID)
	require.NoError(t, err)
	var expired delivery.RuntimeState
	require.NoError(t, json.Unmarshal(event.Snapshot, &expired))
	require.Equal(t, "unknown", expired.Health)
	require.Equal(t, "STALE", expired.Error)
	require.WithinDuration(t, now.Add(2*time.Minute), *expired.LastSuccess, time.Microsecond)
	require.Equal(t, sample.Components, expired.Components)
	_, err = r.RuntimeEventDetail(ctx, uuid.New(), d.BindingID, event.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = r.RuntimeEventDetail(ctx, d.TeamID, uuid.New(), event.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	for i := 0; i < 2; i++ {
		sample.Components[0].Instances = []delivery.Instance{{UID: uuid.New(), Name: "api"}}
		require.NoError(t, r.saveObservation(ctx, d, now.Add(time.Duration(250+i*10)*time.Second), sample))
	}
	require.NoError(t, r.saveObservation(ctx, d, now.Add(270*time.Second), sample))
	events, err = r.RuntimeEvents(ctx, d.TeamID, d.BindingID)
	require.NoError(t, err)
	require.Len(t, events, 7)
	_, err = r.RuntimeOverview(ctx, uuid.New(), d.BindingID, now)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	items, err := r.RuntimeOverview(ctx, d.TeamID, uuid.Nil, now.Add(5*time.Minute))
	require.NoError(t, err)
	require.NotEmpty(t, items)
	for _, item := range items {
		require.Empty(t, item.Runtime.Components)
	}
	after, _, err := r.DeploymentDetail(ctx, d.TeamID, d.ID)
	require.NoError(t, err)
	require.Equal(t, d.Status, after.Status)
}
