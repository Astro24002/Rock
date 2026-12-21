package persistence

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/application"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
)

func (s *ProjectCIStore) deliveryTarget(ctx context.Context, team uuid.UUID, d delivery.Setup) (credential.KubeConfig, []byte, error) {
	return s.checkedTarget(ctx, team, d, nil)
}

func (s *ProjectCIStore) planTarget(ctx context.Context, p delivery.Plan) (credential.KubeConfig, []byte, error) {
	b := p.Binding
	return s.checkedTarget(ctx, b.TeamID, delivery.Setup{TargetID: b.TargetID, EnvironmentID: b.EnvironmentID, TargetVersion: p.TargetVersion}, &p)
}

func (s *ProjectCIStore) checkedTarget(ctx context.Context, team uuid.UUID, d delivery.Setup, plan *delivery.Plan) (credential.KubeConfig, []byte, error) {
	var t credential.DeploymentTarget
	if err := s.db.WithContext(ctx).Where("team_id=? AND id=? AND environment_id=? AND kind='kubernetes'", team, d.TargetID, d.EnvironmentID).Take(&t).Error; err != nil {
		return credential.KubeConfig{}, nil, err
	}
	if t.Version != d.TargetVersion {
		return credential.KubeConfig{}, nil, delivery.ErrConflict
	}
	var env credential.DeliveryEnvironment
	if err := s.db.WithContext(ctx).Where("team_id=? AND id=?", team, d.EnvironmentID).Take(&env).Error; err != nil {
		return credential.KubeConfig{}, nil, err
	}
	staging := env.ApprovalStaging() && (plan == nil && d.ApplicationID != uuid.Nil || plan != nil && plan.ApprovedStaging())
	if !env.AllowDirect() && !staging || plan != nil && (env.AccessLevel != plan.AccessLevel || env.Protection != plan.Protection) {
		return credential.KubeConfig{}, nil, delivery.ErrProtected
	}
	token, err := s.vault.TargetToken(t)
	return t.KubeConfig, token, err
}

func (s *ProjectCIStore) InspectPlan(ctx context.Context, p *delivery.Plan) error {
	cfg, token, err := s.planTarget(ctx, *p)
	if err != nil {
		return err
	}
	defer clear(token)
	if p.Maintenance != nil {
		if err := p.InspectMaintenance(ctx, cfg, token); err != nil {
			return err
		}
		return s.checkMaintenanceBaseline(ctx, *p)
	}
	return p.InspectDirect(ctx, cfg, token)
}

func (s *ProjectCIStore) TargetIdentity(ctx context.Context, team uuid.UUID, d delivery.Setup) (delivery.Identity, error) {
	var identity delivery.Identity
	cfg, token, err := s.deliveryTarget(ctx, team, d)
	if err != nil {
		return identity, err
	}
	defer clear(token)
	identity.Namespace = cfg.Namespace
	identity.ClusterUID, err = credential.NamespaceUID(ctx, cfg, token, "kube-system")
	if err != nil {
		return identity, err
	}
	identity.NamespaceUID, err = credential.NamespaceUID(ctx, cfg, token, cfg.Namespace)
	return identity, err
}

func (r *Repository) ListBindings(ctx context.Context, team, app uuid.UUID) ([]delivery.View, error) {
	db := r.db.WithContext(ctx)
	var bindings []delivery.Binding
	if err := db.Where("team_id=? AND application_id=?", team, app).Order("id").Find(&bindings).Error; err != nil {
		return nil, err
	}
	views := make([]delivery.View, 0, len(bindings))
	for _, b := range bindings {
		v := delivery.View{Binding: b}
		if err := db.Where("team_id=? AND binding_id=? AND version=?", team, b.ID, b.Version).Take(&v.Config).Error; err != nil {
			return nil, err
		}
		var env credential.DeliveryEnvironment
		if err := db.Where("team_id=? AND id=?", team, b.EnvironmentID).Take(&env).Error; err != nil {
			return nil, err
		}
		var t credential.DeploymentTarget
		if err := db.Select("name").Where("team_id=? AND id=?", team, b.TargetID).Take(&t).Error; err != nil {
			return nil, err
		}
		v.Environment, v.Protection, v.Target = env.Name, env.Protection, t.Name
		v.AccessLevel = env.EffectiveAccess()
		views = append(views, v)
	}
	return views, nil
}

func (r *Repository) ConfigureBinding(ctx context.Context, op, team, id uuid.UUID, d delivery.Setup, identity delivery.Identity, now time.Time) error {
	if !d.Resources.Valid() || identity.ClusterUID == uuid.Nil || identity.NamespaceUID == uuid.Nil {
		return delivery.ErrInvalid
	}
	db := r.db.WithContext(ctx)
	lock := clause.Locking{Strength: "UPDATE"}
	var env credential.DeliveryEnvironment
	if err := db.Clauses(lock).Where("team_id=? AND id=?", team, d.EnvironmentID).Take(&env).Error; err != nil {
		return err
	}
	if !env.AllowDirect() && !env.ApprovalStaging() {
		return delivery.ErrProtected
	}
	var t credential.DeploymentTarget
	if err := db.Clauses(lock).Select("namespace,version").Where("team_id=? AND id=? AND environment_id=? AND kind='kubernetes'", team, d.TargetID, d.EnvironmentID).Take(&t).Error; err != nil {
		return err
	}
	if t.Namespace != identity.Namespace || t.Version != d.TargetVersion {
		return delivery.ErrConflict
	}
	var head appRow
	if err := db.Clauses(lock).Where("team_id=? AND id=?", team, d.ApplicationID).Take(&head).Error; err != nil {
		return err
	}
	if head.Archived || head.Version != d.AppVersion {
		return application.ErrConflict
	}
	a, err := r.FindApplication(ctx, team, d.ApplicationID, d.AppVersion)
	if err != nil {
		return err
	}
	b := delivery.Binding{ID: op, TeamID: team, ApplicationID: a.ID, EnvironmentID: d.EnvironmentID, TargetID: d.TargetID, Version: 1, Mode: "direct", ClusterUID: identity.ClusterUID, NamespaceUID: identity.NamespaceUID, Namespace: t.Namespace}
	if id == uuid.Nil {
		if d.ExpectedVersion != 0 {
			return delivery.ErrConflict
		}
		if err = db.Create(&b).Error; err != nil {
			return deploymentWriteError(err)
		}
	} else {
		b = delivery.Binding{}
		if err = db.Clauses(lock).Where("team_id=? AND id=? AND application_id=?", team, id, a.ID).Take(&b).Error; err != nil {
			return err
		}
		if b.Version != d.ExpectedVersion || b.TargetID != d.TargetID || b.EnvironmentID != d.EnvironmentID || b.ClusterUID != identity.ClusterUID || b.NamespaceUID != identity.NamespaceUID || b.Namespace != identity.Namespace {
			return delivery.ErrConflict
		}
		if err := deploymentIdle(db, b); err != nil {
			return err
		}
		b.Version++
		if err = db.Model(&b).Update("version", b.Version).Error; err != nil {
			return err
		}
	}
	for _, component := range a.Components {
		name := a.Slug + "-" + component.Key
		if len(name) > 63 {
			return delivery.ErrInvalid
		}
		for _, kind := range []string{"Deployment", "Service"} {
			claim := delivery.Claim{ClusterUID: b.ClusterUID, Namespace: b.Namespace, Name: name, Kind: kind, TeamID: team, BindingID: b.ID, ComponentID: component.ID}
			var current delivery.Claim
			err = db.Clauses(lock).Where("cluster_uid=? AND namespace=? AND kind=? AND name=?", b.ClusterUID, b.Namespace, kind, name).Take(&current).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				if err = db.Create(&claim).Error; err != nil {
					return deploymentWriteError(err)
				}
				continue
			}
			if err != nil {
				return err
			}
			if current != claim {
				return delivery.ErrConflict
			}
		}
	}
	config := delivery.Config{TeamID: team, BindingID: b.ID, Version: b.Version, OperationID: op, TargetVersion: t.Version, AppVersion: a.Version, Resources: d.Resources, ContentHash: delivery.Hash(d), CreatedAt: now}
	return db.Create(&config).Error
}
