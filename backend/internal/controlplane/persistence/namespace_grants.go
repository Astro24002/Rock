package persistence

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/resources"
	"rock/internal/controlplane/team"
)

type namespaceGrant resources.Grant
type namespaceGrantEvent struct {
	ID                                  uuid.UUID `gorm:"primaryKey"`
	ActorID                             *uuid.UUID
	Namespace, PreviousGrant, NextGrant string
	CreatedAt                           time.Time
}
type namespacePolicyImport struct {
	ID        int
	Completed bool
}

func (r *Repository) NamespaceGrants(ctx context.Context, teamID uuid.UUID) ([]resources.Grant, error) {
	rows := []resources.Grant{}
	q := r.db.WithContext(ctx).Model(&namespaceGrant{}).Order("namespace")
	if teamID != uuid.Nil {
		q = q.Where("team_id=?", teamID)
	}
	err := q.Find(&rows).Error
	return rows, err
}

// Lock the singleton across replicas. Even an empty first boot consumes the import:
// a later file projection must never restore a revoked grant.
func (r *Repository) ImportNamespacePolicy(ctx context.Context, load func() ([]resources.Grant, error)) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var state namespacePolicyImport
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&state, 1).Error; err != nil || state.Completed {
			return err
		}
		grants, err := load()
		if err != nil {
			return err
		}
		for _, g := range grants {
			if err := checkBusinessTeam(tx, g.Team); err != nil {
				return err
			}
			if err := storeGrant(tx, nil, nil, &g); err != nil {
				return err
			}
		}
		return tx.Model(&state).Update("completed", true).Error
	})
}

func checkBusinessTeam(tx *gorm.DB, id uuid.UUID) error {
	var t teamRow
	err := tx.Where("id=? AND platform_marker IS NULL AND status='active'", id).Take(&t).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return resources.ErrDenied
	}
	return err
}

// Compatibility commands cannot revoke, transfer, or revive a namespace
// reserved by the lifecycle, including a retired or quarantined legacy one.
func rejectLifecycleGrant(tx *gorm.DB, name string, env *uuid.UUID) error {
	if err := lockNamespaceAllocation(tx); err != nil {
		return err
	}
	// Legacy transfer/bind commands cannot address one of several grants.
	var teams []string
	if err := tx.Model(&namespaceGrant{}).Clauses(envLock).Where("namespace=?", name).Limit(2).Pluck("team_id", &teams).Error; err != nil {
		return err
	}
	if len(teams) > 1 {
		return resources.ErrDenied
	}
	q := tx.Model(&namespaceLifecycle{}).Where("name=?", name)
	if env != nil {
		q = q.Or("environment_id=?", env)
	}
	err := rejectEnvironmentReferences(q)
	if errors.Is(err, ErrEnvironmentConflict) {
		return resources.ErrDenied
	}
	return err
}

func (r *Repository) AssignNamespace(ctx context.Context, actor uuid.UUID, change resources.Grant, revoke bool) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := NewRepository(tx).FindEffectivePlatformAdmin(ctx, actor, time.Now().UTC()); err != nil {
			return resources.ErrDenied
		}
		if err := rejectLifecycleGrant(tx, change.Namespace, change.Environment); err != nil {
			return err
		}
		var prev namespaceGrant
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("namespace=?", change.Namespace).Take(&prev).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if prev.Revision != change.Revision || revoke && prev.Revision == uuid.Nil {
			return resources.ErrChanged
		}
		var old *resources.Grant
		if prev.Revision != uuid.Nil {
			old = (*resources.Grant)(&prev)
		}
		if revoke {
			return storeGrant(tx, &actor, old, nil)
		}
		if err := checkBusinessTeam(tx, change.Team); err != nil {
			return err
		}
		change.Environment = nil
		if prev.Team == change.Team && prev.UID == change.UID {
			change.Environment = prev.Environment
		}
		return storeGrant(tx, &actor, old, &change)
	})
}

func (r *Repository) BindNamespace(ctx context.Context, actor, teamID uuid.UUID, name string, revision uuid.UUID, env *uuid.UUID) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		m, err := NewRepository(tx).FindEffectiveMembership(ctx, actor, teamID, time.Now().UTC())
		if err != nil || m.Team.Platform || !m.Membership.Role.Has(team.RoleAdmin) {
			return resources.ErrDenied
		}
		if err := rejectLifecycleGrant(tx, name, env); err != nil {
			return err
		}
		lock := clause.Locking{Strength: "UPDATE"}
		if env != nil {
			var target credential.DeliveryEnvironment
			if err := tx.Clauses(lock).Where("team_id=? AND id=?", teamID, *env).Take(&target).Error; err != nil {
				return resources.ErrDenied
			}
		}
		var row namespaceGrant
		if err := tx.Clauses(lock).Where("namespace=? AND team_id=?", name, teamID).Take(&row).Error; err != nil {
			return resources.ErrDenied
		}
		if row.Revision != revision {
			return resources.ErrChanged
		}
		change := resources.Grant(row)
		change.Environment = env
		return storeGrant(tx, &actor, (*resources.Grant)(&row), &change)
	})
}

func storeGrant(tx *gorm.DB, actor *uuid.UUID, old, next *resources.Grant) error {
	var name string
	var err error
	if next == nil {
		name = old.Namespace
		result := tx.Where("namespace=? AND team_id=? AND revision=?", name, old.Team, old.Revision).Delete(&namespaceGrant{})
		if result.Error == nil && result.RowsAffected != 1 {
			return resources.ErrChanged
		}
		err = result.Error
	} else {
		name = next.Namespace
		next.Revision = uuid.New()
		row := (*namespaceGrant)(next)
		if old == nil {
			err = tx.Create(row).Error
		} else {
			result := tx.Model(&namespaceGrant{}).Where("namespace=? AND team_id=? AND revision=?", name, old.Team, old.Revision).Select("*").Updates(row)
			if result.Error == nil && result.RowsAffected != 1 {
				return resources.ErrChanged
			}
			err = result.Error
		}
	}
	if errors.Is(deploymentWriteError(err), credential.ErrDeploymentConflict) {
		return resources.ErrChanged
	}
	if err != nil {
		return err
	}
	prior, err := json.Marshal(old)
	if err != nil {
		return err
	}
	after, err := json.Marshal(next)
	if err != nil {
		return err
	}
	return tx.Create(&namespaceGrantEvent{ID: uuid.New(), ActorID: actor, Namespace: name, PreviousGrant: string(prior), NextGrant: string(after), CreatedAt: time.Now().UTC()}).Error
}
