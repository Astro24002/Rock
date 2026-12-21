package persistence

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/operation"
)

func exerciseRecovery(t *testing.T, r *Repository, team, binding uuid.UUID, setup delivery.Setup, identity delivery.Identity, submit func(uuid.UUID, operation.Type, func(*Repository) error) error, now time.Time) {
	ctx := context.Background()
	feed, err := r.DeploymentFeed(ctx, team)
	require.NoError(t, err)
	require.Len(t, feed, 1)
	require.Empty(t, feed[0].Snapshot)
	first, _, err := r.DeploymentDetail(ctx, team, feed[0].ID)
	require.NoError(t, err)
	require.Equal(t, "succeeded", first.Status)
	foreign, err := r.DeploymentFeed(ctx, uuid.New())
	require.NoError(t, err)
	require.Empty(t, foreign)
	setup.ExpectedVersion = first.ConfigVersion
	setup.Replicas = 6
	id := uuid.New()
	require.NoError(t, submit(id, operation.TypeBindingConfigure, func(tx *Repository) error { return tx.ConfigureBinding(ctx, id, team, binding, setup, identity, now) }))
	req := delivery.PlanRequest{ReleaseID: first.ReleaseID, ConfigVersion: 3, ExpectedGeneration: 1}
	save := func(id uuid.UUID, p delivery.Plan) error {
		p.Components[0].Changes = []delivery.Change{{Kind: "Deployment", Action: "create"}, {Kind: "Service", Action: "create"}}
		request := delivery.Request{PlanRequest: req, ExpiresAt: p.ExpiresAt, PlanHash: delivery.Hash(p), Reason: "test recovery"}
		return submit(id, operation.TypeDeploymentRequest, func(tx *Repository) error {
			return tx.QueueDeployment(ctx, id, team, binding, first.ActorID, first.MembershipID, request, p, func() time.Time { return now })
		})
	}
	second, err := r.PreviewDeployment(ctx, team, binding, req, now)
	require.NoError(t, err)
	id = uuid.New()
	require.NoError(t, save(id, second))
	require.NoError(t, r.db.Model(&delivery.Deployment{}).Where("id=?", id).Updates(map[string]any{"status": "failed", "rollback_safety": "irreversible"}).Error)
	req.ExpectedGeneration = 2
	req.RestoreFrom = &first.ID
	_, err = r.PreviewDeployment(ctx, team, binding, req, now)
	require.ErrorIs(t, err, delivery.ErrRecoveryBlocked)
	_, err = r.PreviewDeployment(ctx, uuid.New(), binding, req, now)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.NoError(t, r.db.Model(&delivery.Deployment{}).Where("id=?", id).Update("rollback_safety", "reversible").Error)
	p, err := r.PreviewDeployment(ctx, team, binding, req, now)
	require.NoError(t, err)
	require.Equal(t, 4, p.Binding.Version)
	require.Equal(t, 3, p.Resources.Replicas)
	require.NoError(t, save(uuid.New(), p))
	require.ErrorIs(t, save(uuid.New(), p), delivery.ErrConflict)
	history, err := r.ListDeployments(ctx, team, binding)
	require.NoError(t, err)
	require.Len(t, history, 3)
	require.Equal(t, first.ID, *history[0].RestoreFrom)
	require.Equal(t, "failed", history[1].Status)
	require.Equal(t, "succeeded", history[2].Status)
	loaded, err := r.PreviewDeployment(ctx, team, binding, delivery.PlanRequest{ReleaseID: first.ReleaseID, ConfigVersion: 4, ExpectedGeneration: 3}, now)
	require.NoError(t, err)
	require.Equal(t, p.ConfigHash, loaded.ConfigHash)
}
