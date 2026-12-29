package persistence

import (
	"context"
	"errors"
	"strings"

	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
)

func deploymentWriteError(err error) error {
	var sqlErr *mysql.MySQLError
	if postgresError(err, "23505") || postgresError(err, "23503") || errors.Is(err, gorm.ErrDuplicatedKey) || errors.As(err, &sqlErr) && (sqlErr.Number == 1062 || sqlErr.Number == 1451 || sqlErr.Number == 1452) {
		return credential.ErrDeploymentConflict
	}
	return err
}
func (s *ProjectCIStore) DeliveryCatalogue(ctx context.Context, team uuid.UUID) ([]credential.DeliveryEnvironment, []credential.DeploymentTarget, error) {
	envs := []credential.DeliveryEnvironment{}
	targets := []credential.DeploymentTarget{}
	query := s.db.WithContext(ctx).Where("team_id = ? AND deleted_at IS NULL", team.String()).Order("name")
	if err := query.Find(&envs).Error; err != nil {
		return nil, nil, err
	}
	for i := range envs {
		envs[i].AccessLevel = envs[i].EffectiveAccess()
	}
	active := s.db.WithContext(ctx).Model(&credential.DeliveryEnvironment{}).Select("id").Where("team_id=? AND deleted_at IS NULL AND status='active'", team)
	err := s.db.WithContext(ctx).Select("id, team_id, name, kind, environment_id, namespace, version").
		Where("team_id = ? AND kind='kubernetes' AND environment_id IN (?)", team, active).Order("name").Find(&targets).Error
	return envs, targets, err
}
func accessRank(level string) int {
	switch level {
	case "normal":
		return 1
	case "protected":
		return 2
	case "approval":
		return 3
	}
	return 0
}

func (s *ProjectCIStore) WriteEnvironment(ctx context.Context, team, id uuid.UUID, name, protection, accessLevel string, remove bool) error {
	switch protection {
	case "", "unknown", "development", "test", "staging", "production":
	default:
		return credential.ErrDeploymentInput
	}
	name = strings.TrimSpace(name)
	if accessLevel != "" && accessRank(accessLevel) == 0 || !remove && (name == "" || len([]rune(name)) > 80) {
		return credential.ErrDeploymentInput
	}
	db := s.db.WithContext(ctx)
	if id == uuid.Nil {
		if remove {
			return credential.ErrDeploymentInput
		}
		env := credential.DeliveryEnvironment{ID: uuid.NewString(), TeamID: team.String(), Name: name, Protection: protection, AccessLevel: accessLevel}
		env.AccessLevel = env.EffectiveAccess()
		return deploymentWriteError(db.Create(&env).Error)
	}
	return deploymentWriteError(db.Transaction(func(tx *gorm.DB) error {
		var env credential.DeliveryEnvironment
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("team_id=? AND id=?", team, id).Take(&env).Error; err != nil {
			return err
		}
		if remove {
			var targets int64
			if err := tx.Model(&credential.DeploymentTarget{}).Where("team_id=? AND environment_id=?", team, id).Count(&targets).Error; err != nil {
				return err
			}
			if targets > 0 {
				return credential.ErrDeploymentConflict
			}
			var grants int64
			if err := tx.Model(&namespaceGrant{}).Where("team_id=? AND environment_id=?", team, id).Count(&grants).Error; err != nil {
				return err
			}
			if grants != 0 {
				return credential.ErrDeploymentConflict
			}
			return tx.Delete(&env).Error
		}
		current := env.EffectiveAccess()
		if protection != "" && protection != env.Protection {
			if env.Protection == "production" {
				return credential.ErrDeploymentConflict
			}
			var bound int64
			if err := tx.Table("application_bindings").Where("team_id=? AND environment_id=?", team, id).Count(&bound).Error; err != nil {
				return err
			}
			if bound != 0 {
				return credential.ErrDeploymentConflict
			}
			env.Protection = protection
		}
		if accessLevel != "" {
			env.AccessLevel = accessLevel
		}
		if accessRank(current) == 0 || accessLevel != "" && accessRank(accessLevel) < accessRank(current) {
			return credential.ErrDeploymentConflict
		}
		return tx.Model(&env).Updates(map[string]any{"name": name, "protection": env.Protection, "access_level": env.EffectiveAccess()}).Error
	}))
}
func (s *ProjectCIStore) WriteTarget(ctx context.Context, team, id uuid.UUID, target credential.DeploymentTarget, token string) error {
	target.Name = strings.TrimSpace(target.Name)
	target.Endpoint = strings.TrimRight(strings.TrimSpace(target.Endpoint), "/")
	if !target.Valid() || (target.Kind == "compose" && token != "") {
		return credential.ErrDeploymentInput
	}
	return deploymentWriteError(s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var env credential.DeliveryEnvironment
		lock := clause.Locking{Strength: "UPDATE"}
		if err := tx.Clauses(lock).Where("team_id = ? AND id = ?", team.String(), target.EnvironmentID).Take(&env).Error; err != nil {
			return err
		}
		target.TeamID = team.String()
		if id == uuid.Nil {
			target.ID = uuid.NewString()
			target.Version = 1
			target.Ciphertext = []byte{}
			if target.Kind == "kubernetes" {
				if err := s.vault.SealTarget(&target, token); err != nil {
					return err
				}
			}
			return tx.Create(&target).Error
		}
		var old credential.DeploymentTarget
		if err := tx.Clauses(lock).Where("team_id = ? AND id = ?", target.TeamID, id.String()).Take(&old).Error; err != nil {
			return err
		}
		if target.Version != old.Version || target.Kind != old.Kind {
			return credential.ErrDeploymentConflict
		}
		// An unbound target can still carry credentials for a restricted environment.
		if target.EnvironmentID != old.EnvironmentID {
			var prior credential.DeliveryEnvironment
			if err := tx.Clauses(lock).Where("team_id=? AND id=?", team, old.EnvironmentID).Take(&prior).Error; err != nil {
				return err
			}
			if prior.Protection == "production" && env.Protection != "production" || accessRank(env.EffectiveAccess()) < accessRank(prior.EffectiveAccess()) || !prior.AllowDirect() && env.AllowDirect() {
				return credential.ErrDeploymentConflict
			}
		}
		if target.EnvironmentID != old.EnvironmentID || target.Endpoint != old.Endpoint || target.CAPEM != old.CAPEM || target.Namespace != old.Namespace {
			if err := targetUnused(tx, team, id); err != nil {
				return err
			}
		}
		target.ID, target.Version, target.Ciphertext, target.KeyID = old.ID, old.Version+1, old.Ciphertext, old.KeyID
		if old.Kind == "kubernetes" {
			if token == "" && (old.Endpoint != target.Endpoint || old.CAPEM != target.CAPEM) {
				return credential.ErrDeploymentInput
			}
			if token != "" {
				if err := s.vault.SealTarget(&target, token); err != nil {
					return err
				}
			}
		}
		return tx.Save(&target).Error
	}))
}
func targetUnused(tx *gorm.DB, team, id uuid.UUID) error {
	for _, model := range []any{&delivery.Binding{}, &delivery.DiscoveryImport{}} {
		var bound int64
		if err := tx.Model(model).Where("team_id=? AND target_id=?", team, id).Count(&bound).Error; err != nil {
			return err
		}
		if bound != 0 {
			return credential.ErrDeploymentConflict
		}
	}
	return nil
}
func (s *ProjectCIStore) DeleteTarget(ctx context.Context, team, id uuid.UUID) error {
	return deploymentWriteError(s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var target credential.DeploymentTarget
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("team_id=? AND id=?", team, id).Take(&target).Error; err != nil {
			return err
		}
		if err := targetUnused(tx, team, id); err != nil {
			return err
		}
		return tx.Where("team_id=?", team).Delete(&target).Error
	}))
}
func (s *ProjectCIStore) kubeTarget(ctx context.Context, team, id uuid.UUID) (credential.KubeConfig, []byte, error) {
	var t credential.DeploymentTarget
	err := s.db.WithContext(ctx).Where("team_id = ? AND id = ? AND kind = 'kubernetes'", team.String(), id.String()).Take(&t).Error
	if err != nil {
		return t.KubeConfig, nil, err
	}
	return s.resolveKubeTarget(ctx, t)
}

// Never use an endpoint, CA or token from a legacy deployment target.
func (s *ProjectCIStore) resolveKubeTarget(ctx context.Context, t credential.DeploymentTarget) (credential.KubeConfig, []byte, error) {
	if s.connection != nil {
		return s.connection(ctx, t)
	}
	teamID, teamErr := uuid.Parse(t.TeamID)
	envID, envErr := uuid.Parse(t.EnvironmentID)
	if teamErr != nil || envErr != nil || t.Kind != "kubernetes" || t.Version < 1 || t.Endpoint != "" || t.CAPEM != "" || t.KeyID != "" || len(t.Ciphertext) != 0 {
		return credential.KubeConfig{}, nil, delivery.ErrConflict
	}
	grant, err := s.OwnedNamespace(ctx, teamID, envID)
	if err != nil || grant.Namespace != t.Namespace || grant.UID == uuid.Nil {
		return credential.KubeConfig{}, nil, delivery.ErrConflict
	}
	cfg, token, err := credential.PlatformKubeConnection(grant.Namespace)
	if err != nil {
		return credential.KubeConfig{}, nil, err
	}
	uid, err := credential.NamespaceUID(ctx, cfg, token, grant.Namespace)
	if err != nil || uid != grant.UID {
		clear(token)
		if err != nil {
			return credential.KubeConfig{}, nil, err
		}
		return credential.KubeConfig{}, nil, delivery.ErrConflict
	}
	cfg.Version = t.Version
	return cfg, token, nil
}
func (s *ProjectCIStore) CheckTarget(ctx context.Context, team, id uuid.UUID) error {
	cfg, token, err := s.kubeTarget(ctx, team, id)
	if err != nil {
		return err
	}
	defer clear(token)
	return credential.CheckKubeConnection(ctx, cfg, token)
}
