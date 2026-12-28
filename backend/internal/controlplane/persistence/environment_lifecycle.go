package persistence

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/namespaceops"
	"rock/internal/controlplane/resources"
	"rock/internal/controlplane/team"
)

type namespaceLifecycle struct {
	ID                                                  uuid.UUID `gorm:"primaryKey"`
	OperationID                                         uuid.UUID `gorm:"uniqueIndex"`
	TeamID                                              uuid.UUID
	EnvironmentID                                       uuid.UUID  `gorm:"uniqueIndex"`
	Name                                                string     `gorm:"uniqueIndex:uk_namespace_live"`
	UID                                                 *uuid.UUID `gorm:"uniqueIndex"`
	Source, Status                                      string
	Version                                             int
	ActiveMarker                                        *int `gorm:"uniqueIndex:uk_namespace_live"`
	CreatedBy                                           uuid.UUID
	CreatedAt, UpdatedAt                                time.Time
	DeletedBy                                           *uuid.UUID
	DeletedAt                                           *time.Time
	ReclaimID                                           *uuid.UUID `gorm:"uniqueIndex"`
	LegacyRevision                                      *uuid.UUID
	LegacyLogs, LegacySecretMetadata, LegacyAllowCreate *bool
}

func (namespaceLifecycle) TableName() string { return "namespace_lifecycle" }

type namespaceAPI interface {
	CheckName(string) error
	Create(context.Context, string, uuid.UUID) (uuid.UUID, error)
	Verify(context.Context, string, uuid.UUID, bool) error
	Inventory(context.Context, string, uuid.UUID) (namespaceops.Inventory, error)
	Delete(context.Context, string, uuid.UUID) error
	Close()
}

type EnvironmentLifecycle struct {
	*Repository
	connect func() (namespaceAPI, error)
}

func NewEnvironmentLifecycle(r *Repository) *EnvironmentLifecycle {
	return &EnvironmentLifecycle{Repository: r, connect: func() (namespaceAPI, error) { return namespaceops.InCluster() }}
}

// The immutable receipt is independent of grants, which can be revoked. Never
// treat the old policy import or a manually inserted grant as proof of Create.
func ownedLifecycle(db *gorm.DB) *gorm.DB {
	return db.Table("namespace_lifecycle l").Select("l.*").
		Joins("JOIN environment_commands c ON c.id=l.operation_id AND c.object_id=l.environment_id AND c.team_id=l.team_id AND c.actor_id=l.created_by AND c.action='environment.create' AND c.status='active'").
		Joins("JOIN environment_events v ON v.operation_id=c.id AND v.phase='received' AND v.object_id=l.environment_id AND v.team_id=l.team_id AND v.namespace=l.name AND v.namespace_uid=l.uid").
		Joins("JOIN team_delivery_environments e ON e.id=l.environment_id AND e.team_id=l.team_id AND e.name=l.name").
		Where("l.source='rock' AND l.uid IS NOT NULL AND l.uid<>?", uuid.Nil)
}

// OwnedNamespace checks the database fence. The caller must additionally
// verify the returned UID against the apiserver before using the SA.
func (r *Repository) OwnedNamespace(ctx context.Context, teamID, environmentID uuid.UUID) (resources.Grant, error) {
	var g namespaceGrant
	err := ownedLifecycle(r.db.WithContext(ctx)).Select("g.*").
		Joins("JOIN teams t ON t.id=l.team_id AND t.status='active' AND t.platform_marker IS NULL AND t.deleted_at IS NULL").
		Joins("JOIN namespace_grants g ON g.namespace=l.name AND g.uid=l.uid AND g.team_id=l.team_id AND g.environment_id=l.environment_id").
		Where("l.team_id=? AND l.environment_id=? AND l.status='active' AND l.active_marker=1 AND l.deleted_at IS NULL AND e.status='active' AND e.deleted_at IS NULL AND e.active_marker=1 AND e.type_id IS NOT NULL", teamID, environmentID).Take(&g).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && g.Revision == uuid.Nil {
		return resources.Grant{}, resources.ErrDenied
	}
	return resources.Grant(g), err
}

func envPolicy(t EnvironmentType) (string, string) {
	if t.Builtin {
		switch t.Slug {
		case "dev":
			return "development", "normal"
		case "test":
			return "test", "normal"
		case "staging":
			return "staging", "approval"
		case "prod":
			return "production", "approval"
		}
	}
	return "unknown", "protected"
}

func (s *EnvironmentLifecycle) Create(ctx context.Context, a EnvironmentActor, tid, typeID uuid.UUID, note string) (EnvironmentResult, error) {
	note = strings.TrimSpace(note)
	if tid == uuid.Nil || typeID == uuid.Nil || utf8.RuneCountInString(note) > 500 {
		return EnvironmentResult{}, ErrEnvironmentInput
	}
	cmd := newEnvironmentCommand(a, "environment.create", tid, uuid.Nil, []any{typeID, note})
	var api namespaceAPI
	defer func() {
		if api != nil {
			api.Close()
		}
	}()
	var l namespaceLifecycle
	cmd, replay, err := s.environmentWrite(ctx, cmd, func(tx *gorm.DB, c *environmentCommand) error {
		tm, err := envTeam(tx, tid)
		if err != nil {
			return err
		}
		t, err := lockEnvType(tx, typeID)
		if err != nil {
			return err
		}
		if t.Scope != "teams" && t.Scope != "global" {
			return ErrEnvironmentConflict
		}
		if !t.Builtin && t.Scope == "teams" {
			var grant environmentTypeTeam
			if err := tx.Clauses(envLock).Where("team_id=? AND type_id=?", tid, typeID).Take(&grant).Error; err != nil {
				return err
			}
		}
		name := tm.Slug + "-" + t.Slug
		if !namespaceops.ValidName(name) {
			return ErrEnvironmentInput
		}
		if err := lockNamespaceAllocation(tx); err != nil {
			return err
		}
		if err := rejectEnvironmentReferences(tx.Model(&namespaceGrant{}).Where("namespace=?", name)); err != nil {
			return err
		}
		if err := rejectEnvironmentReferences(tx.Model(&credential.DeploymentTarget{}).Where("namespace=?", name)); err != nil {
			return err
		}
		api, err = s.connect()
		if err != nil {
			return err
		}
		if err := api.CheckName(name); err != nil {
			return err
		}
		marker := 1
		c.ObjectID, c.Status = uuid.New(), "queued"
		env := credential.DeliveryEnvironment{ID: c.ObjectID.String(), TeamID: tid.String(), TypeID: &typeID, Name: name, Note: note, Status: "creating", Version: 1, ActiveMarker: &marker}
		env.Protection, env.AccessLevel = envPolicy(t)
		if err := tx.Create(&env).Error; err != nil {
			return err
		}
		l = namespaceLifecycle{ID: uuid.New(), OperationID: c.ID, TeamID: tid, EnvironmentID: c.ObjectID, Name: name, Source: "rock", Status: "creating", Version: 1, ActiveMarker: &marker, CreatedBy: a.ID}
		return tx.Create(&l).Error
	})
	if err != nil {
		return EnvironmentResult{}, err
	}
	if replay {
		switch cmd.Status {
		case "conflict":
			err = namespaceops.ErrExists
		case "exception":
			err = namespaceops.ErrUnavailable
		}
		return cmd.EnvironmentResult, err
	}
	// Commit the dispatch fence before the only POST. Restart recovery never
	// retries a POST for which a response could have been lost.
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := cmd.authorize(tx); err != nil {
			return err
		}
		return cmd.transition(tx, "creating")
	})
	if err != nil {
		return cmd.EnvironmentResult, err
	}
	uid, createErr := api.Create(ctx, l.Name, cmd.ID)
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	if createErr != nil || uid == uuid.Nil {
		status := "exception"
		if errors.Is(createErr, namespaceops.ErrExists) {
			status = "conflict"
		} else {
			createErr = namespaceops.ErrUnavailable
		}
		if err := s.failCreate(finish, &cmd, status); err != nil {
			return cmd.EnvironmentResult, err
		}
		return cmd.EnvironmentResult, createErr
	}
	// A separate durable receipt permits recovery after activation DB errors.
	err = s.db.WithContext(finish).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&l).Where("status='creating' AND uid IS NULL AND operation_id=? AND name=?", cmd.ID, l.Name).Update("uid", uid)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrEnvironmentConflict
		}
		return cmd.transition(tx, "received")
	})
	if err != nil {
		return cmd.EnvironmentResult, err
	}
	l.UID = &uid
	err = s.activate(finish, api, &cmd, l)
	return cmd.EnvironmentResult, err
}

func (s *EnvironmentLifecycle) failCreate(ctx context.Context, cmd *environmentCommand, status string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := cmd.transition(tx, status); err != nil {
			return err
		}
		fields := map[string]any{"status": status, "version": gorm.Expr("version+1")}
		if status == "conflict" {
			fields["active_marker"] = nil
		}
		if err := tx.Model(&namespaceLifecycle{}).Where("operation_id=? AND status='creating'", cmd.ID).Updates(fields).Error; err != nil {
			return err
		}
		if status == "conflict" {
			fields["deleted_at"] = time.Now().UTC()
		}
		return tx.Model(&credential.DeliveryEnvironment{}).Where("id=? AND status='creating'", cmd.ObjectID).Updates(fields).Error
	})
}

func (s *EnvironmentLifecycle) activate(ctx context.Context, api namespaceAPI, cmd *environmentCommand, l namespaceLifecycle) error {
	if cmd.Status != "received" || cmd.TeamID == nil || l.OperationID != cmd.ID || l.TeamID != *cmd.TeamID || l.EnvironmentID != cmd.ObjectID || l.CreatedBy != cmd.ActorID || l.Source != "rock" || l.UID == nil || *l.UID == uuid.Nil {
		return ErrEnvironmentConflict
	}
	var receipt environmentEvent
	if err := s.db.WithContext(ctx).Where("operation_id=? AND phase='received' AND namespace=? AND namespace_uid=? AND object_id=? AND team_id=?", cmd.ID, l.Name, l.UID, l.EnvironmentID, l.TeamID).Take(&receipt).Error; err != nil {
		return err
	}
	if err := api.Verify(ctx, l.Name, *l.UID, true); err != nil {
		if errors.Is(err, namespaceops.ErrAbsent) || errors.Is(err, namespaceops.ErrChanged) {
			if fail := s.failCreate(ctx, cmd, "exception"); fail != nil {
				return fail
			}
		}
		return err
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := cmd.authorize(tx); err != nil {
			return err
		}
		if err := cmd.transition(tx, "active"); err != nil {
			return err
		}
		res := tx.Model(&credential.DeliveryEnvironment{}).Where("id=? AND team_id=? AND status='creating' AND name=? AND deleted_at IS NULL", l.EnvironmentID, l.TeamID, l.Name).Update("status", "active")
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrEnvironmentConflict
		}
		res = tx.Model(&l).Where("operation_id=? AND uid=? AND status='creating'", cmd.ID, *l.UID).Updates(map[string]any{"status": "active", "version": 2})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrEnvironmentConflict
		}
		g := resources.Grant{Team: l.TeamID, Environment: &l.EnvironmentID, Namespace: l.Name, UID: *l.UID}
		if err := rejectEnvironmentReferences(tx.Model(&namespaceGrant{}).Where("namespace=? OR uid=?", l.Name, *l.UID)); err != nil {
			return err
		}
		if err := storeGrant(tx, &cmd.ActorID, nil, &g); err != nil {
			return err
		}
		target := credential.DeploymentTarget{ID: uuid.NewString(), TeamID: l.TeamID.String(), EnvironmentID: l.EnvironmentID.String(), Name: l.Name, Kind: "kubernetes", Ciphertext: []byte{}, KubeConfig: credential.KubeConfig{Namespace: l.Name, Version: 1}}
		return tx.Create(&target).Error
	})
	if errors.Is(err, team.ErrAccessDenied) || errors.Is(err, gorm.ErrRecordNotFound) {
		cmd.Status = "received"
		if fail := s.failCreate(ctx, cmd, "exception"); fail != nil {
			return fail
		}
	}
	return err
}
