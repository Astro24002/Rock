package persistence

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/verification"
)

func teamLifecycleFixture(t *testing.T) (*Repository, uuid.UUID, uuid.UUID) {
	t.Helper()
	db := newTestDB(t)
	admin := seedUser(t, db, identity.UserStatusActive, "admin@example.invalid")
	seedPlatformRole(t, db, admin.ID, team.PlatformRoleAdmin)
	row := seedTeam(t, db, "test-team", team.TeamStatusActive)
	return NewRepository(db), uuid.MustParse(admin.ID), uuid.MustParse(row.ID)
}

func TestTeamLifecycleDeleteAndReplay(t *testing.T) {
	r, actor, id := teamLifecycleFixture(t)
	ctx, now := t.Context(), time.Now().UTC()
	member := seedUser(t, r.db, identity.UserStatusActive, "user@example.invalid")
	m := seedMembership(t, r.db, member.ID, id.String(), team.RoleAdmin, team.MembershipStatusActive, now, nil)
	require.NoError(t, r.db.Model(&member).Update("default_membership_id", m.ID).Error)
	user := uuid.MustParse(member.ID)
	name, note := "  新名称  ", "  备注  "
	edit := TeamChange{ExpectedVersion: 1, Name: &name, Note: &note}
	_, err := r.ChangeTeam(ctx, user, id, "edit", "req", edit, false, now)
	require.ErrorIs(t, err, team.ErrPlatformRoleRequired)
	first, err := r.ChangeTeam(ctx, actor, id, "edit", "req", edit, false, now)
	require.NoError(t, err)
	require.Equal(t, 2, first.Version)
	name = "新名称"
	replayed, err := r.ChangeTeam(ctx, actor, id, "edit", "req2", edit, false, now)
	require.NoError(t, err)
	require.Equal(t, first, replayed)
	got, err := r.FindTeam(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "备注", got.Note)
	require.Equal(t, name, got.Name)
	_, err = r.ChangeTeam(ctx, actor, id, "stale", "req", edit, false, now)
	require.ErrorIs(t, err, ErrTeamConflict)
	_, err = r.ChangeTeam(ctx, actor, id, "edit", "req", TeamChange{ExpectedVersion: 2}, true, now)
	require.ErrorIs(t, err, ErrOperationIdempotencyConflict)
	quota, err := r.ProjectQuota(ctx, id)
	require.NoError(t, err)
	require.Equal(t, project.Quota{Total: 20, Daily: 3, Monthly: 20}, quota)
	quota.Daily = 1
	require.NoError(t, r.SetProjectQuota(ctx, id, quota))
	stored, err := r.ProjectQuota(ctx, id)
	require.NoError(t, err)
	require.Equal(t, quota, stored)
	remove := TeamChange{ExpectedVersion: 2, ConfirmName: name}
	deleted, err := r.ChangeTeam(ctx, actor, id, "remove", "req", remove, true, now)
	require.NoError(t, err)
	again, err := r.ChangeTeam(ctx, actor, id, "remove", "req", remove, true, now)
	require.NoError(t, err)
	require.Equal(t, deleted, again)
	_, err = r.FindEffectiveMembership(ctx, user, id, now)
	require.ErrorIs(t, err, team.ErrAccessDenied)
	retained, err := r.FindUser(ctx, user)
	require.NoError(t, err)
	require.Nil(t, retained.DefaultMembershipID)
	require.NoError(t, r.db.First(&m).Error)
	require.Equal(t, "revoked", m.Status)
	require.Equal(t, 2, m.Version)
	_, err = r.TeamResources(ctx, id)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = r.ProjectQuota(ctx, id)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.ErrorIs(t, r.SetProjectQuota(ctx, id, quota), gorm.ErrRecordNotFound)
	directory, err := r.ListAccountTeams(ctx)
	require.NoError(t, err)
	require.Empty(t, directory)
	got.ID = uuid.New()
	require.ErrorIs(t, r.CreateTeam(ctx, got), ErrTeamSlugAlreadyExists)
}

func TestTeamLifecycleBlockersAndRollback(t *testing.T) {
	r, actor, id := teamLifecycleFixture(t)
	ctx, now := t.Context(), time.Now().UTC()
	env := credential.DeliveryEnvironment{ID: uuid.NewString(), TeamID: id.String(), Name: "private-name"}
	require.NoError(t, r.db.Create(&env).Error)
	require.NoError(t, r.db.Create(&credential.DeploymentTarget{ID: uuid.NewString(), TeamID: id.String(), EnvironmentID: env.ID}).Error)
	remove := func() (TeamChangeResult, error) {
		return r.ChangeTeam(ctx, actor, id, "delete", "req", TeamChange{ExpectedVersion: 1}, true, now)
	}
	result, err := remove()
	require.ErrorIs(t, err, ErrTeamBlocked)
	require.Equal(t, map[string]int64{"team_delivery_environments": 1, "team_deployment_targets": 1}, result.Blockers)
	require.NoError(t, r.db.Model(&env).Update("deleted_at", now).Error)
	if !r.db.Migrator().HasTable("namespace_lifecycle") {
		require.NoError(t, r.db.Exec("CREATE TABLE namespace_lifecycle (id TEXT,team_id TEXT,status TEXT)").Error)
	}
	require.NoError(t, r.db.Exec("INSERT INTO namespace_lifecycle (id,team_id,status) VALUES (?,?,?)", uuid.NewString(), id, "pending").Error)
	result, err = remove()
	require.ErrorIs(t, err, ErrTeamBlocked)
	require.Equal(t, map[string]int64{"namespace_lifecycle": 1}, result.Blockers)
	require.NoError(t, r.db.Exec("UPDATE namespace_lifecycle SET status='completed'").Error)
	m := seedMembership(t, r.db, actor.String(), id.String(), team.RoleViewer, team.MembershipStatusActive, now, nil)
	require.NoError(t, r.db.Exec("CREATE TRIGGER reject_receipt BEFORE INSERT ON team_changes BEGIN SELECT RAISE(ABORT, 'rollback'); END").Error)
	_, err = remove()
	require.ErrorContains(t, err, "rollback")
	require.NoError(t, r.db.First(&m).Error)
	require.Equal(t, "active", m.Status)
	require.NoError(t, r.db.Exec("DROP TRIGGER reject_receipt").Error)
	_, err = remove()
	require.NoError(t, err)
}

func TestTeamLifecycleDispatchFence(t *testing.T) {
	r, actor, id := teamLifecycleFixture(t)
	ctx, now := t.Context(), time.Now().UTC()
	seedMembership(t, r.db, actor.String(), id.String(), team.RoleAdmin, team.MembershipStatusActive, now, nil)
	queue := func(kind outbox.EventType, aggregate outbox.AggregateType) uuid.UUID {
		op := testOperation(actor.String(), uuid.NewString(), now)
		op.TeamID, op.Type, op.ScopeType = &id, operation.TypeProjectCIRun, operation.ScopeTeam
		if kind == outbox.EventDeploymentRequested {
			op.Type = operation.TypeDeploymentRequest
		}
		require.NoError(t, r.CreateOperation(ctx, op))
		msg := testOutbox(op.ID, now)
		msg.EventType, msg.AggregateType, msg.AggregateID = kind, aggregate, op.ID
		require.NoError(t, r.CreateOutbox(ctx, msg))
		return op.ID
	}
	build := queue(outbox.EventProjectCIRequested, outbox.AggregateTypeProjectCI)
	run := projectci.Run{ID: build, TeamID: id, ProjectID: uuid.New(), RequestedBy: actor, Result: projectci.Result{Status: "pending"}}
	require.NoError(t, r.CreateProjectCIRun(ctx, run))
	run.ID = queue(outbox.EventProjectCIRequested, outbox.AggregateTypeProjectCI)
	run.Status, run.WorkflowUID = "running", "pinned"
	require.NoError(t, r.CreateProjectCIRun(ctx, run))
	d := delivery.Deployment{ID: queue(outbox.EventDeploymentRequested, outbox.AggregateTypeDeployment), TeamID: id, Status: "queued"}
	require.NoError(t, r.db.Create(&d).Error)
	require.NoError(t, r.db.Create(&verification.Record{ID: uuid.NewString(), TeamID: id.String(), Status: "pending", NextCheck: now}).Error)
	lease, err := r.ClaimDeployment(ctx, now)
	require.NoError(t, err)
	status := team.TeamStatusDisabled
	_, err = r.ChangeTeam(ctx, actor, id, "disable", "req", TeamChange{ExpectedVersion: 1, Status: &status}, false, now)
	require.NoError(t, err)
	_, err = r.FindEffectiveMembership(ctx, actor, id, now)
	require.ErrorIs(t, err, team.ErrAccessDenied)
	require.ErrorIs(t, r.RecordDeployment(ctx, lease, delivery.Event{Code: "WRITE_INTENT"}, false, now), projectci.ErrNoWork)
	claim, err := r.ClaimProjectCI(ctx, now)
	require.NoError(t, err)
	require.Equal(t, run.ID, claim.RunID)
	require.NoError(t, r.ObserveProjectCI(ctx, claim, projectci.Result{Status: "succeeded", WorkflowUID: "pinned"}, now, now))
	blocked := func() {
		_, err := r.ClaimProjectCI(ctx, now)
		require.ErrorIs(t, err, projectci.ErrNoWork)
		_, err = r.ClaimDeployment(ctx, now.Add(2*time.Minute))
		require.ErrorIs(t, err, projectci.ErrNoWork)
		_, err = r.ClaimVerification(ctx, now)
		require.ErrorIs(t, err, projectci.ErrNoWork)
	}
	blocked()
	status = team.TeamStatusActive
	_, err = r.ChangeTeam(ctx, actor, id, "enable", "req", TeamChange{ExpectedVersion: 2, Status: &status}, false, now)
	require.NoError(t, err)
	blocked()
	_, err = r.ChangeTeam(ctx, actor, id, "resume", "req", TeamChange{ExpectedVersion: 3, ConfirmResume: true}, false, now)
	require.NoError(t, err)
	claim, err = r.ClaimProjectCI(ctx, now)
	require.NoError(t, err)
	require.Equal(t, build, claim.RunID)
	_, err = r.ClaimDeployment(ctx, now.Add(2*time.Minute))
	require.NoError(t, err)
	_, err = r.ClaimVerification(ctx, now)
	require.NoError(t, err)
}
