package persistence

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/team"
)

var (
	ErrEnvironmentInput    = errors.New("invalid environment command")
	ErrEnvironmentConflict = errors.New("environment changed or in use")
	envLock                = clause.Locking{Strength: "UPDATE"}
)

type EnvironmentActor struct {
	ID             uuid.UUID
	Key, RequestID string
}

type EnvironmentResult struct {
	ID       uuid.UUID `json:"operation_id" gorm:"primaryKey"`
	ObjectID uuid.UUID `json:"id"`
	Status   string    `json:"status"`
}

type environmentCommand struct {
	EnvironmentResult              `gorm:"embedded"`
	ActorID                        uuid.UUID
	TeamID                         *uuid.UUID
	Action, RequestID, RequestHash string
	KeyHash                        string `gorm:"uniqueIndex"`
	CreatedAt, UpdatedAt           time.Time
	Namespace                      string `gorm:"-"`
}

type environmentEvent struct {
	OperationID       uuid.UUID `gorm:"primaryKey"`
	Phase             string    `gorm:"primaryKey"`
	ActorID           uuid.UUID
	TeamID            *uuid.UUID
	Action, RequestID string
	ObjectID          uuid.UUID
	Namespace         string
	NamespaceUID      *uuid.UUID
	CreatedAt         time.Time
}

func MigrateEnvironmentLifecycle(db *gorm.DB) error {
	if err := db.AutoMigrate(&EnvironmentType{}, &environmentTypeTeam{}, &environmentCommand{}, &environmentEvent{}, &namespaceLifecycle{}, &environmentPlan{}); err != nil {
		return err
	}
	if err := db.Exec("CREATE UNIQUE INDEX IF NOT EXISTS uk_grant_environment ON namespace_grants(environment_id)").Error; err != nil {
		return err
	}
	for i, t := range []EnvironmentType{{Slug: "dev", Name: "开发"}, {Slug: "test", Name: "测试"}, {Slug: "staging", Name: "预发布"}, {Slug: "prod", Name: "生产"}} {
		t.ID = uuid.MustParse(fmt.Sprintf("00000000-0000-4000-8000-%012d", i+1))
		t.Builtin, t.Scope, t.Version = true, "global", 1
		if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&t).Error; err != nil {
			return err
		}
	}
	return nil
}

func envHash(input any) string {
	data, _ := json.Marshal(input)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func newEnvironmentCommand(a EnvironmentActor, action string, tid, id uuid.UUID, input any) environmentCommand {
	c := environmentCommand{EnvironmentResult: EnvironmentResult{ID: uuid.New(), ObjectID: id, Status: "succeeded"}, ActorID: a.ID, Action: action, RequestID: a.RequestID, RequestHash: envHash([]any{id, input})}
	if tid != uuid.Nil {
		c.TeamID = &tid
	}
	if a.Key != "" {
		c.KeyHash = envHash([]any{a.ID, action, tid, a.Key})
	}
	return c
}

func (cmd environmentCommand) event(tx *gorm.DB, phase string) error {
	e := environmentEvent{OperationID: cmd.ID, Phase: phase, ActorID: cmd.ActorID, TeamID: cmd.TeamID, Action: cmd.Action, RequestID: cmd.RequestID, ObjectID: cmd.ObjectID}
	if cmd.Namespace != "" {
		e.Namespace, e.NamespaceUID = cmd.Namespace, &cmd.ObjectID
	}
	if phase == "received" {
		var l namespaceLifecycle
		if err := tx.Clauses(envLock).Where("operation_id=? AND environment_id=? AND uid IS NOT NULL AND source='rock'", cmd.ID, cmd.ObjectID).Take(&l).Error; err != nil {
			return err
		}
		e.Namespace, e.NamespaceUID = l.Name, l.UID
	}
	return tx.Create(&e).Error
}

func (cmd *environmentCommand) transition(tx *gorm.DB, next string) error {
	res := tx.Model(&environmentCommand{}).Where("id=? AND status=?", cmd.ID, cmd.Status).Update("status", next)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return ErrEnvironmentConflict
	}
	cmd.Status = next
	return cmd.event(tx, next)
}

func envTeam(tx *gorm.DB, id uuid.UUID) (teamRow, error) {
	var t teamRow
	err := tx.Clauses(envLock).Where("id=? AND status='active' AND platform_marker IS NULL AND deleted_at IS NULL", id).Take(&t).Error
	return t, err
}

func envPlatform(tx *gorm.DB, actor uuid.UUID) error {
	_, err := NewRepository(tx.Clauses(envLock).Session(&gorm.Session{})).FindEffectivePlatformAdmin(tx.Statement.Context, actor, time.Now().UTC())
	return err
}

func envAdmin(tx *gorm.DB, actor, tid uuid.UUID) (teamRow, error) {
	t, err := envTeam(tx, tid)
	if err != nil {
		return t, err
	}
	var m membershipRow
	err = effectiveMembershipQuery(tx, actor, time.Now().UTC()).Clauses(envLock).Where("team_memberships.team_id=?", tid).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && !team.Role(m.Role).Has(team.RoleAdmin) {
		return t, team.ErrAccessDenied
	}
	return t, err
}

func (cmd environmentCommand) authorize(tx *gorm.DB) error {
	if cmd.ActorID == uuid.Nil || cmd.KeyHash == "" {
		return ErrEnvironmentInput
	}
	if cmd.Action == "environment.create" || cmd.Action == "environment.delete" {
		if cmd.TeamID == nil {
			return ErrEnvironmentInput
		}
		_, err := envAdmin(tx, cmd.ActorID, *cmd.TeamID)
		return err
	}
	return envPlatform(tx, cmd.ActorID)
}

func (cmd environmentCommand) replay(tx *gorm.DB) (environmentCommand, bool, error) {
	var old environmentCommand
	err := tx.Where("key_hash=?", cmd.KeyHash).Take(&old).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return old, false, nil
	}
	if err == nil && old.RequestHash != cmd.RequestHash {
		err = ErrEnvironmentConflict
	}
	return old, err == nil, err
}

// Authorization takes current, locking reads before checking receipts. All
// subsequent decisions about mutable business rows use locking reads as well.
func (r *Repository) environmentWrite(ctx context.Context, cmd environmentCommand, change func(*gorm.DB, *environmentCommand) error) (environmentCommand, bool, error) {
	var replay bool
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := cmd.authorize(tx); err != nil {
			return err
		}
		prior, found, err := cmd.replay(tx)
		if err != nil {
			return err
		}
		if found {
			cmd, replay = prior, true
			return nil
		}
		if err := change(tx, &cmd); err != nil {
			return err
		}
		if err := tx.Create(&cmd).Error; err != nil {
			return err
		}
		return cmd.event(tx, cmd.Status)
	})
	if err != nil {
		if errors.Is(deploymentWriteError(err), credential.ErrDeploymentConflict) || strings.Contains(err.Error(), "UNIQUE constraint failed") {
			err = ErrEnvironmentConflict
		}
		r.auditEnvironmentFailure(ctx, cmd, err)
	}
	return cmd, replay, err
}

func (r *Repository) auditEnvironmentFailure(ctx context.Context, cmd environmentCommand, cause error) {
	phase := "failed"
	if errors.Is(cause, team.ErrAccessDenied) || errors.Is(cause, team.ErrPlatformRoleRequired) {
		phase = "denied"
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	_ = cmd.event(r.db.WithContext(finish), phase)
}
