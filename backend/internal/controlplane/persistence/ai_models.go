package persistence

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/aimodel"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/outbox"

	"time"
)

type modelProviderRow struct {
	OperationID  string        `gorm:"type:char(36);not null;uniqueIndex:uk_model_providers_operation"`
	ID           string        `gorm:"type:char(36);primaryKey"`
	TeamID       string        `gorm:"type:char(36);not null;uniqueIndex:uk_model_providers_name,priority:1"`
	OwnerUserID  string        `gorm:"type:char(36);not null;uniqueIndex:uk_model_providers_name,priority:2"`
	Name         string        `gorm:"type:varchar(64);not null;uniqueIndex:uk_model_providers_name,priority:3"`
	CredentialID string        `gorm:"type:char(36);not null"`
	Data         []byte        `gorm:"type:json;not null"`
	Credential   credentialRow `gorm:"foreignKey:CredentialID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	Team         teamRow       `gorm:"foreignKey:TeamID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	Owner        userRow       `gorm:"foreignKey:OwnerUserID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	Operation    operationRow  `gorm:"foreignKey:OperationID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
}

func (modelProviderRow) TableName() string { return "model_providers" }

type modelBindingRow struct {
	OperationID          string                           `gorm:"type:char(36);not null;uniqueIndex:uk_model_bindings_operation"`
	ID                   string                           `gorm:"type:char(36);primaryKey"`
	TeamID               string                           `gorm:"type:char(36);not null;uniqueIndex:uk_model_bindings_name,priority:1"`
	OwnerUserID          string                           `gorm:"type:char(36);not null;uniqueIndex:uk_model_bindings_name,priority:2"`
	Name                 string                           `gorm:"type:varchar(64);not null;uniqueIndex:uk_model_bindings_name,priority:3"`
	ProviderID           string                           `gorm:"type:char(36);not null"`
	EnvironmentVersionID string                           `gorm:"type:char(36);not null"`
	Data                 []byte                           `gorm:"type:json;not null"`
	Provider             modelProviderRow                 `gorm:"foreignKey:ProviderID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	Version              developmentEnvironmentVersionRow `gorm:"foreignKey:EnvironmentVersionID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	Team                 teamRow                          `gorm:"foreignKey:TeamID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	Owner                userRow                          `gorm:"foreignKey:OwnerUserID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	Operation            operationRow                     `gorm:"foreignKey:OperationID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
}

func (modelBindingRow) TableName() string { return "model_bindings" }

type modelCheckRow struct {
	OperationID       string          `gorm:"type:char(36);not null;uniqueIndex:uk_model_checks_operation"`
	ID                string          `gorm:"type:char(36);primaryKey"`
	BindingID         string          `gorm:"type:char(36);not null;index:idx_model_checks_binding"`
	ActiveBindingID   *string         `gorm:"type:char(36);uniqueIndex:uk_model_checks_active;check:chk_model_checks_active,(status IN ('pending','running') AND active_binding_id = binding_id AND active_binding_id IS NOT NULL) OR (status IN ('passed','failed') AND active_binding_id IS NULL)"`
	RequestedByUserID string          `gorm:"type:char(36);not null"`
	Status            string          `gorm:"type:varchar(20);not null;check:chk_model_checks_status,status IN ('pending','running','passed','failed')"`
	Phase             string          `gorm:"type:varchar(40);not null"`
	ErrorCode         string          `gorm:"type:varchar(100);not null"`
	Result            []byte          `gorm:"type:json;not null"`
	CreatedAt         time.Time       `gorm:"not null"`
	UpdatedAt         time.Time       `gorm:"not null"`
	Binding           modelBindingRow `gorm:"foreignKey:BindingID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	Requester         userRow         `gorm:"foreignKey:RequestedByUserID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	Operation         operationRow    `gorm:"foreignKey:OperationID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
}

func (modelCheckRow) TableName() string { return "model_checks" }
func (r *Repository) FindUsableModelCredential(ctx context.Context, teamID, id, owner uuid.UUID, now time.Time) (credential.Metadata, error) {
	values, err := r.ListCredentials(ctx, owner, teamID, now)
	if err != nil {
		return credential.Metadata{}, credential.ErrNotFound
	}
	u, err := r.FindEffectiveMembership(ctx, owner, teamID, now)
	if err != nil || !u.Membership.Role.CanDevelop() {
		return credential.Metadata{}, credential.ErrNotFound
	}
	for _, m := range values {
		if m.ID == id && m.OwnerUserID == owner && m.Kind == credential.ModelAPIKey && m.Status == "active" {
			return m, nil
		}
	}
	return credential.Metadata{}, credential.ErrNotFound
}
func (r *Repository) CreateModelProvider(ctx context.Context, p aimodel.Provider) error {
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	row := modelProviderRow{OperationID: p.ID.String(), ID: p.ID.String(), TeamID: p.TeamID.String(), OwnerUserID: p.OwnerUserID.String(), Name: p.Name, CredentialID: p.CredentialID.String(), Data: data}
	err = r.db.WithContext(ctx).Omit(clause.Associations).Create(&row).Error
	if catalogueDuplicate(err, "uk_model_providers_name", "model_providers.team_id") {
		return aimodel.ErrNameExists
	}
	return err
}
func (r *Repository) CreateModelBinding(ctx context.Context, b aimodel.Binding) error {
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	row := modelBindingRow{OperationID: b.ID.String(), ID: b.ID.String(), TeamID: b.TeamID.String(), OwnerUserID: b.OwnerUserID.String(), Name: b.Name, ProviderID: b.ProviderID.String(), EnvironmentVersionID: b.EnvironmentVersionID.String(), Data: data}
	err = r.db.WithContext(ctx).Omit(clause.Associations).Create(&row).Error
	if catalogueDuplicate(err, "uk_model_bindings_name", "model_bindings.team_id") {
		return aimodel.ErrNameExists
	}
	return err
}
func (r *Repository) FindModelProvider(ctx context.Context, teamID, id, owner uuid.UUID) (p aimodel.Provider, err error) {
	var row modelProviderRow
	err = r.db.WithContext(ctx).Where("id = ? AND team_id = ? AND owner_user_id = ?", id.String(), teamID.String(), owner.String()).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return p, aimodel.ErrNotFound
	}
	if err != nil {
		return
	}
	err = json.Unmarshal(row.Data, &p)
	return
}
func (r *Repository) FindModelBinding(ctx context.Context, teamID, id, owner uuid.UUID) (b aimodel.Binding, err error) {
	var row modelBindingRow
	err = r.db.WithContext(ctx).Where("id = ? AND team_id = ? AND owner_user_id = ?", id.String(), teamID.String(), owner.String()).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return b, aimodel.ErrNotFound
	}
	if err != nil {
		return
	}
	err = json.Unmarshal(row.Data, &b)
	return
}
func (r *Repository) ListModelProviders(ctx context.Context, teamID, owner uuid.UUID) (values []aimodel.Provider, err error) {
	values = []aimodel.Provider{}
	var rows []modelProviderRow
	if err = r.db.WithContext(ctx).Where("team_id = ? AND owner_user_id = ?", teamID.String(), owner.String()).Order("name").Find(&rows).Error; err != nil {
		return
	}
	for _, row := range rows {
		var p aimodel.Provider
		if err = json.Unmarshal(row.Data, &p); err != nil {
			return
		}
		values = append(values, p)
	}
	return
}
func (r *Repository) ListModelBindings(ctx context.Context, teamID, owner uuid.UUID) (values []aimodel.Binding, err error) {
	values = []aimodel.Binding{}
	var rows []modelBindingRow
	if err = r.db.WithContext(ctx).Where("team_id = ? AND owner_user_id = ?", teamID.String(), owner.String()).Order("name").Find(&rows).Error; err != nil {
		return
	}
	for _, row := range rows {
		var b aimodel.Binding
		if err = json.Unmarshal(row.Data, &b); err != nil {
			return
		}
		values = append(values, b)
	}
	return
}
func (r *Repository) CreateModelCheck(ctx context.Context, c aimodel.Check) error {
	data, _ := json.Marshal(c.Result)
	active := c.BindingID.String()
	row := modelCheckRow{OperationID: c.ID.String(), ID: c.ID.String(), BindingID: active, ActiveBindingID: &active, RequestedByUserID: c.RequestedByUserID.String(), Status: c.Status, Phase: c.Phase, Result: data, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt}
	err := r.db.WithContext(ctx).Omit(clause.Associations).Create(&row).Error
	if catalogueDuplicate(err, "uk_model_checks_active", "model_checks.active_binding_id") {
		return aimodel.ErrInProgress
	}
	return err
}
func mapModelCheck(row modelCheckRow) (c aimodel.Check, err error) {
	if c.ID, err = uuid.Parse(row.ID); err != nil {
		return
	}
	if c.BindingID, err = uuid.Parse(row.BindingID); err != nil {
		return
	}
	if c.RequestedByUserID, err = uuid.Parse(row.RequestedByUserID); err != nil {
		return
	}
	c.Status, c.Phase, c.ErrorCode = row.Status, row.Phase, row.ErrorCode
	c.CreatedAt, c.UpdatedAt = row.CreatedAt.UTC(), row.UpdatedAt.UTC()
	err = json.Unmarshal(row.Result, &c.Result)
	return
}
func (r *Repository) ListModelChecks(ctx context.Context, id uuid.UUID) (values []aimodel.Check, err error) {
	values = []aimodel.Check{}
	var rows []modelCheckRow
	if err = r.db.WithContext(ctx).Where("binding_id = ?", id.String()).Order("created_at DESC, id DESC").Limit(10).Find(&rows).Error; err != nil {
		return
	}
	for _, row := range rows {
		var c aimodel.Check
		if c, err = mapModelCheck(row); err != nil {
			return
		}
		values = append(values, c)
	}
	return
}

func (r *Repository) RequireVerifiedModelBinding(ctx context.Context, teamID, id, owner, versionID uuid.UUID, now time.Time) error {
	b, err := r.FindModelBinding(ctx, teamID, id, owner)
	if err != nil {
		return err
	}
	if b.EnvironmentVersionID != versionID {
		return aimodel.ErrNotFound
	}
	p, err := r.FindModelProvider(ctx, teamID, b.ProviderID, owner)
	if err != nil {
		return err
	}
	if _, err = r.FindUsableModelCredential(ctx, teamID, p.CredentialID, owner, now); err != nil {
		return err
	}
	checks, err := r.ListModelChecks(ctx, id)
	if err != nil {
		return err
	}
	if len(checks) == 0 || checks[0].Status != "passed" || !checks[0].Result.Passed() {
		return aimodel.ErrUnverified
	}
	return nil
}
func (r *Repository) ClaimModelCheck(ctx context.Context, now time.Time, lease time.Duration) (c aimodel.Claim, err error) {
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row outboxRow
		q := tx.Where("event_type = ? AND aggregate_type = ?", outbox.EventModelCheckRequested, outbox.AggregateTypeModelCheck).Scopes(runtimeAvailable(now)).Order("created_at,id")
		if tx.Dialector.Name() != "sqlite" {
			q = q.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"})
		}
		if err := q.First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return aimodel.ErrNoWork
			}
			return err
		}
		var e error
		if c.MessageID, e = uuid.Parse(row.ID); e != nil {
			return e
		}
		if c.CheckID, e = uuid.Parse(row.AggregateID); e != nil {
			return e
		}
		c.Token = uuid.New()
		res := tx.Model(&modelCheckRow{}).Where("id = ? AND status IN ('pending','running')", row.AggregateID).Updates(map[string]any{"status": "running", "phase": "starting", "updated_at": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errors.New("invalid model check state")
		}
		return tx.Model(&outboxRow{}).Where("id = ?", row.ID).Updates(map[string]any{"status": outbox.StatusProcessing, "lease_token": c.Token.String(), "lease_until": now.Add(lease), "attempts": gorm.Expr("attempts + 1"), "updated_at": now}).Error
	})
	return
}
func (r *Repository) modelCheckLease(ctx context.Context, c aimodel.Claim, now time.Time) *gorm.DB {
	return r.db.WithContext(ctx).Model(&outboxRow{}).Where("id = ? AND aggregate_id = ? AND event_type = ? AND status = ? AND lease_token = ? AND lease_until >= ?", c.MessageID.String(), c.CheckID.String(), outbox.EventModelCheckRequested, outbox.StatusProcessing, c.Token.String(), now)
}
func (r *Repository) LoadModelCheck(ctx context.Context, c aimodel.Claim) (in aimodel.Input, err error) {
	var event outboxRow
	if err = r.modelCheckLease(ctx, c, time.Now().UTC()).First(&event).Error; err != nil {
		return in, aimodel.ErrLeaseLost
	}
	var row modelCheckRow
	if err = r.db.WithContext(ctx).First(&row, "id = ?", c.CheckID.String()).Error; err != nil {
		return
	}
	if in.Check, err = mapModelCheck(row); err != nil {
		return
	}
	var b modelBindingRow
	if err = r.db.WithContext(ctx).First(&b, "id = ?", row.BindingID).Error; err != nil {
		return
	}
	if err = json.Unmarshal(b.Data, &in.Configuration.Binding); err != nil {
		return
	}
	binding := in.Configuration.Binding
	if binding.OwnerUserID != in.Check.RequestedByUserID {
		return in, aimodel.Fail("MODEL_CHECK_NOT_AUTHORIZED")
	}
	if in.Configuration.Provider, err = r.FindModelProvider(ctx, binding.TeamID, binding.ProviderID, binding.OwnerUserID); err != nil {
		return
	}
	if _, err = r.FindUsableModelCredential(ctx, binding.TeamID, in.Configuration.Provider.CredentialID, binding.OwnerUserID, time.Now().UTC()); err != nil {
		return in, aimodel.Fail("MODEL_CREDENTIAL_UNAVAILABLE")
	}
	if in.Version, err = r.FindDevelopmentEnvironmentVersion(ctx, binding.EnvironmentVersionID); err != nil {
		return
	}
	env, err := r.FindDevelopmentEnvironment(ctx, in.Version.EnvironmentID)
	if err != nil {
		return in, err
	}
	if !env.VisibleTo(binding.TeamID) {
		return in, aimodel.Fail("MODEL_CHECK_NOT_AUTHORIZED")
	}
	return in, nil
}
func (r *Repository) ObserveModelCheck(ctx context.Context, c aimodel.Claim, phase string, now time.Time) error {
	return r.writeModelCheck(ctx, c, phase, nil, "", now)
}
func (r *Repository) FinishModelCheck(ctx context.Context, c aimodel.Claim, result aimodel.Result, code string, now time.Time) error {
	return r.writeModelCheck(ctx, c, "complete", &result, code, now)
}
func (r *Repository) writeModelCheck(ctx context.Context, c aimodel.Claim, phase string, result *aimodel.Result, code string, now time.Time) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := NewRepository(tx).modelCheckLease(ctx, c, now)
		if tx.Dialector.Name() != "sqlite" {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var event outboxRow
		if err := q.First(&event).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return aimodel.ErrLeaseLost
			}
			return err
		}
		updates := map[string]any{"phase": phase, "updated_at": now}
		if result != nil {
			data, _ := json.Marshal(result)
			updates["result"] = data
			status, eventStatus := "passed", outbox.StatusPublished
			if code != "" {
				status, eventStatus = "failed", outbox.StatusFailed
			}
			updates["status"], updates["error_code"], updates["active_binding_id"] = status, code, nil
			if err := tx.Model(&outboxRow{}).Where("id = ?", event.ID).Updates(map[string]any{"status": eventStatus, "lease_token": nil, "lease_until": nil, "last_error": code, "updated_at": now}).Error; err != nil {
				return err
			}
		}
		res := tx.Model(&modelCheckRow{}).Where("id = ? AND status = 'running'", c.CheckID.String()).Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return aimodel.ErrLeaseLost
		}
		return nil
	})
}
