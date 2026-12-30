package persistence

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/namespaceops"
)

type EnvironmentType struct {
	ID        uuid.UUID   `json:"id" gorm:"primaryKey"`
	Name      string      `json:"name"`
	Slug      string      `json:"slug" gorm:"uniqueIndex"`
	Scope     string      `json:"scope"`
	Builtin   bool        `json:"builtin"`
	Version   int         `json:"version"`
	Note      string      `json:"note"`
	TeamIDs   []uuid.UUID `json:"team_ids,omitempty" gorm:"-"`
	InUse     bool        `json:"in_use" gorm:"-"`
	Occupied  bool        `json:"occupied" gorm:"-"`
	Namespace string      `json:"namespace,omitempty" gorm:"-"`
}

type environmentTypeTeam struct {
	TypeID uuid.UUID `gorm:"primaryKey"`
	TeamID uuid.UUID `gorm:"primaryKey"`
}

type EnvironmentTypeInput struct {
	Name    string      `json:"name"`
	Scope   string      `json:"scope"`
	Note    string      `json:"note"`
	TeamIDs []uuid.UUID `json:"team_ids"`
}

func (r *Repository) EnvironmentTypes(ctx context.Context, actor, tid uuid.UUID) ([]EnvironmentType, error) {
	db := r.db.WithContext(ctx)
	types := []EnvironmentType{}
	var prefix string
	query := db.Model(&EnvironmentType{})
	usage := db.Model(&credential.DeliveryEnvironment{}).Where("type_id IS NOT NULL AND deleted_at IS NULL")
	if tid == uuid.Nil {
		if _, err := r.FindEffectivePlatformAdmin(ctx, actor, time.Now().UTC()); err != nil {
			return nil, err
		}
	} else {
		m, err := r.FindEffectiveMembership(ctx, actor, tid, time.Now().UTC())
		if err != nil {
			return nil, err
		}
		if m.Team.Platform {
			return nil, ErrEnvironmentInput
		}
		query = query.Where("builtin = ? OR scope='global' OR id IN (?)", true, db.Model(&environmentTypeTeam{}).Select("type_id").Where("team_id=?", tid))
		usage = usage.Where("team_id=?", tid)
		prefix = m.Team.Slug + "-"
	}
	if err := query.Order("builtin DESC,id").Find(&types).Error; err != nil {
		return nil, err
	}
	var grants []environmentTypeTeam
	if tid == uuid.Nil {
		if err := db.Order("team_id").Find(&grants).Error; err != nil {
			return nil, err
		}
	}
	var ids []string
	if err := usage.Distinct().Pluck("type_id", &ids).Error; err != nil {
		return nil, err
	}
	byType := map[uuid.UUID][]uuid.UUID{}
	for _, g := range grants {
		byType[g.TypeID] = append(byType[g.TypeID], g.TeamID)
	}
	for i := range types {
		t := &types[i]
		if tid != uuid.Nil {
			t.Namespace = prefix + t.Slug
		}
		if t.Builtin {
			t.Scope = "global"
		} else {
			t.TeamIDs = byType[t.ID]
		}
		t.InUse = slices.Contains(ids, t.ID.String())
		t.Occupied = tid != uuid.Nil && t.InUse
	}
	return types, nil
}

func normalizeEnvIDs(ids []uuid.UUID) []uuid.UUID {
	ids = slices.Clone(ids)
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	return slices.Compact(ids)
}

func lockEnvType(tx *gorm.DB, id uuid.UUID) (EnvironmentType, error) {
	var t EnvironmentType
	err := tx.Clauses(envLock).Where("id=?", id).Take(&t).Error
	return t, err
}

func envTypeUnusedOutside(tx *gorm.DB, id uuid.UUID, allowed []uuid.UUID) error {
	q := tx.Model(&credential.DeliveryEnvironment{}).Where("type_id=? AND deleted_at IS NULL", id)
	if len(allowed) > 0 {
		q = q.Where("team_id NOT IN ?", allowed)
	}
	return rejectEnvironmentReferences(q)
}

func rejectEnvironmentReferences(q *gorm.DB) error {
	// Lock the first conflicting row, not an aggregate (invalid on PostgreSQL).
	var matches []int
	if err := q.Clauses(envLock).Select("1").Limit(1).Find(&matches).Error; err != nil {
		return err
	}
	if len(matches) > 0 {
		return ErrEnvironmentConflict
	}
	return nil
}

// The slug is accepted only by POST. PATCH replaces the editable fields and
// explicit authorizations together, with an optimistic version check.
func (r *Repository) SaveEnvironmentType(ctx context.Context, a EnvironmentActor, id uuid.UUID, slug string, version int, in EnvironmentTypeInput) (EnvironmentResult, error) {
	in.Name, in.Note = strings.TrimSpace(in.Name), strings.TrimSpace(in.Note)
	in.TeamIDs = normalizeEnvIDs(in.TeamIDs)
	create := id == uuid.Nil
	if create && (!namespaceops.ValidName(slug) || version != 0) || !create && (slug != "" || version < 1) {
		return EnvironmentResult{}, ErrEnvironmentInput
	}
	if in.Name == "" || utf8.RuneCountInString(in.Name) > 80 || utf8.RuneCountInString(in.Note) > 500 {
		return EnvironmentResult{}, ErrEnvironmentInput
	}
	if in.Scope != "teams" && in.Scope != "global" || slices.Contains(in.TeamIDs, uuid.Nil) {
		return EnvironmentResult{}, ErrEnvironmentInput
	}
	if in.Scope == "global" && (create || len(in.TeamIDs) != 0) {
		return EnvironmentResult{}, ErrEnvironmentInput
	}
	action := "type.update"
	if create {
		action = "type.create"
	}
	cmd := newEnvironmentCommand(a, action, uuid.Nil, id, []any{slug, version, in})
	cmd, _, err := r.environmentWrite(ctx, cmd, func(tx *gorm.DB, c *environmentCommand) error {
		for _, tid := range in.TeamIDs {
			if _, err := envTeam(tx, tid); errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrEnvironmentInput
			} else if err != nil {
				return err
			}
		}
		if create {
			c.ObjectID = uuid.New()
			t := EnvironmentType{ID: c.ObjectID, Slug: slug, Name: in.Name, Scope: in.Scope, Note: in.Note, Version: 1}
			if err := tx.Create(&t).Error; err != nil {
				return err
			}
		} else {
			t, err := lockEnvType(tx, id)
			if err != nil {
				return err
			}
			if t.Version != version {
				return ErrEnvironmentConflict
			}
			if t.Builtin != (in.Scope == "global") {
				return ErrEnvironmentInput
			}
			if !t.Builtin {
				if err := envTypeUnusedOutside(tx, id, in.TeamIDs); err != nil {
					return err
				}
			}
			if err := tx.Model(&t).Updates(map[string]any{"name": in.Name, "scope": in.Scope, "note": in.Note, "version": version + 1}).Error; err != nil {
				return err
			}
			if err := tx.Where("type_id=?", id).Delete(&environmentTypeTeam{}).Error; err != nil {
				return err
			}
		}
		for _, tid := range in.TeamIDs {
			if err := tx.Create(&environmentTypeTeam{TypeID: c.ObjectID, TeamID: tid}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	return cmd.EnvironmentResult, err
}

func (r *Repository) DeleteEnvironmentType(ctx context.Context, a EnvironmentActor, id uuid.UUID, version int) (EnvironmentResult, error) {
	if id == uuid.Nil || version < 1 {
		return EnvironmentResult{}, ErrEnvironmentInput
	}
	cmd := newEnvironmentCommand(a, "type.delete", uuid.Nil, id, version)
	cmd, _, err := r.environmentWrite(ctx, cmd, func(tx *gorm.DB, c *environmentCommand) error {
		t, err := lockEnvType(tx, id)
		if err != nil {
			return err
		}
		if t.Builtin || t.Version != version {
			return ErrEnvironmentConflict
		}
		if err := envTypeUnusedOutside(tx, id, nil); err != nil {
			return err
		}
		if err := tx.Where("type_id=?", id).Delete(&environmentTypeTeam{}).Error; err != nil {
			return err
		}
		return tx.Delete(&t).Error
	})
	return cmd.EnvironmentResult, err
}

func (r *Repository) SetTeamEnvironmentTypes(ctx context.Context, a EnvironmentActor, tid uuid.UUID, ids []uuid.UUID) (EnvironmentResult, error) {
	if tid == uuid.Nil || ids == nil || slices.Contains(ids, uuid.Nil) {
		return EnvironmentResult{}, ErrEnvironmentInput
	}
	ids = normalizeEnvIDs(ids)
	cmd := newEnvironmentCommand(a, "type.grant", tid, tid, ids)
	cmd, _, err := r.environmentWrite(ctx, cmd, func(tx *gorm.DB, c *environmentCommand) error {
		if _, err := envTeam(tx, tid); err != nil {
			return err
		}
		var types []EnvironmentType
		if err := tx.Clauses(envLock).Where("builtin = ? AND scope='teams'", false).Order("id").Find(&types).Error; err != nil {
			return err
		}
		var current []environmentTypeTeam
		if err := tx.Clauses(envLock).Where("team_id=?", tid).Find(&current).Error; err != nil {
			return err
		}
		found := 0
		for _, t := range types {
			want := slices.Contains(ids, t.ID)
			if want {
				found++
			}
			grant := environmentTypeTeam{TypeID: t.ID, TeamID: tid}
			if want == slices.Contains(current, grant) {
				continue
			}
			if want {
				if err := tx.Create(&grant).Error; err != nil {
					return err
				}
			} else {
				if err := rejectEnvironmentReferences(tx.Model(&credential.DeliveryEnvironment{}).Where("team_id=? AND type_id=? AND deleted_at IS NULL", tid, t.ID)); err != nil {
					return err
				}
				if err := tx.Delete(&grant).Error; err != nil {
					return err
				}
			}
			if err := tx.Model(&t).Update("version", t.Version+1).Error; err != nil {
				return err
			}
		}
		if found != len(ids) {
			return ErrEnvironmentInput
		}
		return nil
	})
	return cmd.EnvironmentResult, err
}
