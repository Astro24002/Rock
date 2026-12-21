package persistence

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/workspace"
	"rock/internal/controlplane/workspaceaccess"
)

func TestHealthOutageRevokesCredentialsAndRecoveryPreservesWorkspace(t *testing.T) {
	repo, service, w := accessFixture(t)
	ctx := context.Background()
	ticket, err := service.Issue(ctx, w.OwnerUserID, w.TeamID, w.ProjectID, w.ID, time.Now().Add(time.Hour))
	require.NoError(t, err)
	_, session, err := service.Exchange(ctx, w.ID, ticket.Ticket)
	require.NoError(t, err)
	unused, err := service.Issue(ctx, w.OwnerUserID, w.TeamID, w.ProjectID, w.ID, time.Now().Add(time.Hour))
	require.NoError(t, err)
	now := time.Now().UTC()
	observed := w.Runtime
	observed.Health = &workspace.Health{Status: "degraded", ErrorCode: "WORKSPACE_IDE_UNHEALTHY", CheckedAt: &now}
	observed.IDEReady = false
	require.NoError(t, repo.SaveWorkspaceHealth(ctx, w, observed, now))
	current, err := repo.FindWorkspace(ctx, w.ID)
	require.NoError(t, err)
	require.Equal(t, workspace.StatusReady, current.Status)
	require.Equal(t, w.Version, current.Version)
	require.Equal(t, w.Note, current.Note)
	require.Equal(t, w.Runtime.InstanceID, current.Runtime.InstanceID)
	require.NotEqual(t, w.Runtime.AccessGeneration, current.Runtime.AccessGeneration)
	require.False(t, service.Available(current, current.OwnerUserID, team.RoleDeveloper))
	_, _, _, err = service.Resolve(ctx, w.ID, session)
	require.ErrorIs(t, err, workspaceaccess.ErrInvalidCredential)
	_, _, err = service.Exchange(ctx, w.ID, unused.Ticket)
	require.ErrorIs(t, err, workspaceaccess.ErrInvalidCredential)
	now = time.Now().UTC()
	observed.IDEReady = true
	observed.Health = &workspace.Health{Status: "healthy", CheckedAt: &now}
	require.NoError(t, repo.SaveWorkspaceHealth(ctx, current, observed, now))
	recovered, err := repo.FindWorkspace(ctx, w.ID)
	require.NoError(t, err)
	require.True(t, service.Available(recovered, w.OwnerUserID, team.RoleDeveloper))
	require.Equal(t, current.Runtime.AccessGeneration, recovered.Runtime.AccessGeneration)
	_, _, _, err = service.Resolve(ctx, w.ID, session)
	require.ErrorIs(t, err, workspaceaccess.ErrInvalidCredential)
	_, err = service.Issue(ctx, w.OwnerUserID, w.TeamID, w.ProjectID, w.ID, now.Add(time.Hour))
	require.NoError(t, err)
}

func TestStaleHealthDeniesConnectionsAndFencesCredentialsAfterRecovery(t *testing.T) {
	repo, service, w := accessFixture(t)
	ctx := context.Background()
	ticket, err := service.Issue(ctx, w.OwnerUserID, w.TeamID, w.ProjectID, w.ID, time.Now().Add(time.Hour))
	require.NoError(t, err)
	_, session, err := service.Exchange(ctx, w.ID, ticket.Ticket)
	require.NoError(t, err)
	stale := time.Now().UTC().Add(-workspace.HealthFreshness)
	w.Runtime.Health.CheckedAt = &stale
	require.NoError(t, repo.db.Model(&workspaceRow{}).Where("id = ?", w.ID.String()).Update("runtime_details", accessRuntimeJSON(t, w.Runtime)).Error)
	_, _, _, err = service.Resolve(ctx, w.ID, session)
	require.ErrorIs(t, err, workspaceaccess.ErrNotReady)
	_, err = service.Issue(ctx, w.OwnerUserID, w.TeamID, w.ProjectID, w.ID, time.Now().Add(time.Hour))
	require.ErrorIs(t, err, workspaceaccess.ErrNotReady)
	now := time.Now().UTC()
	observed := w.Runtime
	observed.Health = &workspace.Health{Status: "healthy", CheckedAt: &now}
	require.NoError(t, repo.SaveWorkspaceHealth(ctx, w, observed, now))
	_, _, _, err = service.Resolve(ctx, w.ID, session)
	require.ErrorIs(t, err, workspaceaccess.ErrInvalidCredential)
}

func TestHealthObservationCannotOverwriteLifecycleOrNewerObservations(t *testing.T) {
	for _, kind := range []string{"pause", "note", "old", "instance"} {
		t.Run(kind, func(t *testing.T) {
			repo, _, w := accessFixture(t)
			ctx, now := context.Background(), time.Now().UTC()
			observed := w.Runtime
			observed.Health = &workspace.Health{Status: "healthy", CheckedAt: &now}
			switch kind {
			case "pause":
				require.NoError(t, repo.QueueWorkspaceAction(ctx, w, w.Version, workspace.ActionPause, now))
			case "note":
				_, err := repo.UpdateWorkspaceNote(ctx, w.ID, w.Version, "concurrent note", now)
				require.NoError(t, err)
			case "old":
				observed.Health = w.Runtime.Health
			case "instance":
				w.Runtime.InstanceID = "different"
			}
			require.ErrorIs(t, repo.SaveWorkspaceHealth(ctx, w, observed, now), ErrWorkspaceVersionConflict)
			current, err := repo.FindWorkspace(ctx, w.ID)
			require.NoError(t, err)
			if kind == "pause" {
				require.Equal(t, workspace.StatusPausing, current.Status)
				require.Nil(t, current.Runtime.Health)
			}
			if kind == "note" {
				require.Equal(t, "concurrent note", current.Note)
			}
		})
	}
}

func TestHealthCanRecoverFromAnInvalidFutureObservation(t *testing.T) {
	repo, service, w := accessFixture(t)
	ctx, now := context.Background(), time.Now().UTC()
	future := now.Add(time.Hour)
	w.Runtime.Health.CheckedAt = &future
	require.NoError(t, repo.db.Model(&workspaceRow{}).Where("id = ?", w.ID.String()).Update("runtime_details", accessRuntimeJSON(t, w.Runtime)).Error)
	require.False(t, service.Available(w, w.OwnerUserID, team.RoleDeveloper))
	observed := w.Runtime
	observed.Health = &workspace.Health{Status: "healthy", CheckedAt: &now}
	require.NoError(t, repo.SaveWorkspaceHealth(ctx, w, observed, now))
	current, err := repo.FindWorkspace(ctx, w.ID)
	require.NoError(t, err)
	require.True(t, service.Available(current, w.OwnerUserID, team.RoleDeveloper))
	require.NotEqual(t, w.Runtime.AccessGeneration, current.Runtime.AccessGeneration)
}
