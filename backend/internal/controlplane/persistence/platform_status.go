package persistence

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/delivery"
)

// Nil means the source was unavailable, not that the count was zero.
type PlatformActions struct {
	PasswordChanged *bool  `json:"password_changed"`
	FirstTeam       *bool  `json:"first_team"`
	FirstMember     *bool  `json:"first_member"`
	PendingReclaims *int64 `json:"pending_reclaims"`
	RuntimeIssues   *int64 `json:"runtime_issues"`
	RuntimeUnknown  *int64 `json:"runtime_unknown"`
}

func (r *Repository) PlatformActions(ctx context.Context, actor uuid.UUID, now time.Time, observe bool) PlatformActions {
	db := r.db.WithContext(ctx)
	var a PlatformActions
	var changed bool
	if db.Raw(`SELECT password_hash NOT LIKE 'initial:%' AND password_hash <> '' FROM login_accounts WHERE user_id = ?`, actor.String()).Row().Scan(&changed) == nil {
		a.PasswordChanged = &changed
	}
	var team, member bool
	if db.Raw(`SELECT EXISTS(SELECT 1 FROM teams WHERE status='active' AND platform_marker IS NULL AND deleted_at IS NULL)`).Row().Scan(&team) == nil {
		a.FirstTeam = &team
	}
	if db.Raw(`SELECT EXISTS(SELECT 1 FROM team_memberships m JOIN teams t ON t.id=m.team_id JOIN users u ON u.id=m.user_id
		WHERE t.status='active' AND t.platform_marker IS NULL AND t.deleted_at IS NULL AND u.status='active'
		AND m.status='active' AND m.effective_at <= ? AND (m.expires_at IS NULL OR m.expires_at > ?))`, now, now).Row().Scan(&member) == nil {
		a.FirstMember = &member
	}
	var pending int64
	if retiredLifecycle(db).Where("l.status='pending'").Distinct("l.id").Count(&pending).Error == nil {
		a.PendingReclaims = &pending
	}
	if observe {
		a.RuntimeIssues, a.RuntimeUnknown = r.runtimeCounts(ctx, now)
	}
	return a
}

func (r *Repository) runtimeCounts(ctx context.Context, now time.Time) (*int64, *int64) {
	// Stream only health fields; don't materialize instance lists or old generations.
	query := `SELECT JSON_EXTRACT(o.sample,'$.health'), JSON_EXTRACT(o.sample,'$.last_success_at')
		FROM application_bindings b JOIN deployments d ON d.binding_id=b.id AND d.team_id=b.team_id AND d.generation=b.generation
		LEFT JOIN runtime_observations o ON o.binding_id=b.id AND o.team_id=b.team_id AND o.generation=b.generation
			AND o.failures=0 AND JSON_EXTRACT(o.sample,'$.error') IS NULL`
	if r.db.Dialector.Name() == "postgres" {
		query = `SELECT o.sample->>'health', o.sample->>'last_success_at'
			FROM application_bindings b JOIN deployments d ON d.binding_id=b.id AND d.team_id=b.team_id AND d.generation=b.generation
			LEFT JOIN runtime_observations o ON o.binding_id=b.id AND o.team_id=b.team_id AND o.generation=b.generation
			AND o.failures=0 AND o.sample->'error' IS NULL`
	}
	rows, err := r.db.WithContext(ctx).Raw(query).Rows()
	if err != nil {
		return nil, nil
	}
	defer rows.Close()
	var issues, unknown int64
	for rows.Next() {
		var health, success *string
		if rows.Scan(&health, &success) != nil {
			return nil, nil
		}
		if health == nil || success == nil {
			unknown++
			continue
		}
		// MariaDB JSON_EXTRACT returns a quoted scalar; SQLite returns text.
		if r.db.Dialector.Name() == "mysql" {
			if json.Unmarshal([]byte(*health), health) != nil || json.Unmarshal([]byte(*success), success) != nil {
				return nil, nil
			}
		}
		last, _ := time.Parse(time.RFC3339Nano, *success)
		s := delivery.RuntimeState{Health: *health, LastSuccess: &last}
		switch s.At(now).Health {
		case "drifted", "degraded":
			issues++
		case "healthy", "progressing":
		default:
			unknown++
		}
	}
	if rows.Err() != nil {
		return nil, nil
	}
	return &issues, &unknown
}

func (r *Repository) PlatformSchema(ctx context.Context) (int64, bool, error) {
	var version int64
	var dirty bool
	err := r.db.WithContext(ctx).Raw(`SELECT version, dirty FROM schema_migrations WHERE (SELECT COUNT(*) FROM schema_migrations) = 1`).Row().Scan(&version, &dirty)
	if err != nil || version < 0 {
		return 0, false, errors.New("schema unavailable")
	}
	return version, dirty, nil
}
