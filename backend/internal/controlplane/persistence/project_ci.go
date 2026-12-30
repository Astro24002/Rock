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
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/projectci"
)

type projectCIConfigRow struct {
	SecretMode            string    `gorm:"type:varchar(10)"`
	RegistryKey           string    `gorm:"type:varchar(63);not null;default:default"`
	EnvironmentParameters []byte    `gorm:"type:blob"`
	PlatformVersion       int       `gorm:"not null;default:0"`
	ProjectID             string    `gorm:"type:char(36);primaryKey"`
	TeamID                string    `gorm:"type:char(36);not null"`
	Version               int       `gorm:"not null"`
	ServerURL             string    `gorm:"type:varchar(2048);not null"`
	Namespace             string    `gorm:"type:varchar(63);not null"`
	Template              string    `gorm:"type:varchar(63);not null"`
	CredentialID          string    `gorm:"type:char(36);not null"`
	Enabled               bool      `gorm:"not null"`
	UpdatedAt             time.Time `gorm:"not null"`
}

func (projectCIConfigRow) TableName() string { return "project_ci_configs" }

func (r *Repository) CIRegistryNamespace(ctx context.Context, teamID uuid.UUID) (string, error) {
	t, err := r.FindTeam(ctx, teamID)
	if err != nil {
		return "", err
	}
	return projectci.RegistryNamespace(t.Name, t.Slug), nil
}

func (r *Repository) ListTeamWorkflows(ctx context.Context, teamID uuid.UUID) ([]projectci.TeamWorkflow, error) {
	rows := []projectci.TeamWorkflow{}
	err := r.db.WithContext(ctx).Table("projects AS p").
		Select("p.id AS project_id, p.name AS project_name, COALESCE(c.template, '') AS template, COALESCE(c.enabled, false) AS enabled").
		Joins("LEFT JOIN project_ci_configs AS c ON c.project_id = p.id AND c.team_id = p.team_id").
		Where("p.team_id = ? AND p.status = ?", teamID.String(), "active").
		Order("p.name, p.id").Scan(&rows).Error
	return rows, err
}

type projectCIRunRow struct {
	ID              string    `gorm:"type:char(36);primaryKey"`
	TeamID          string    `gorm:"type:char(36);not null"`
	ProjectID       string    `gorm:"type:char(36);not null;index:idx_project_ci_created,priority:1"`
	RequestedBy     string    `gorm:"type:char(36);not null"`
	Configuration   []byte    `gorm:"type:blob;not null"`
	RepositoryURL   string    `gorm:"type:varchar(2048);not null"`
	Branch          string    `gorm:"type:varchar(255);not null"`
	Commit          string    `gorm:"column:commit_sha;type:char(40);not null"`
	WorkflowName    string    `gorm:"type:varchar(63);not null"`
	Status          string    `gorm:"type:varchar(20);not null;check:chk_project_ci_status,status IN ('pending','running','succeeded','failed','canceled')"`
	CancelRequested bool      `gorm:"not null"`
	Result          []byte    `gorm:"type:longblob;not null"`
	CreatedAt       time.Time `gorm:"not null;index:idx_project_ci_created,priority:2"`
	UpdatedAt       time.Time `gorm:"not null"`
}

func (projectCIRunRow) TableName() string { return "project_ci_runs" }

func (r *Repository) FindProjectCIConfig(ctx context.Context, id uuid.UUID) (*projectci.Config, error) {
	var row projectCIConfigRow
	err := r.db.WithContext(ctx).Where("project_id = ?", id.String()).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var environment map[string]string
	if len(row.EnvironmentParameters) > 0 {
		if err := json.Unmarshal(row.EnvironmentParameters, &environment); err != nil {
			return nil, err
		}
	}
	return &projectci.Config{SecretMode: row.SecretMode, RegistryKey: row.RegistryKey, Environment: environment, PlatformVersion: row.PlatformVersion, ProjectID: id, TeamID: uuid.MustParse(row.TeamID), Version: row.Version, ServerURL: row.ServerURL, Namespace: row.Namespace, Template: row.Template, CredentialID: uuid.MustParse(row.CredentialID), Enabled: row.Enabled, UpdatedAt: row.UpdatedAt.UTC()}, nil
}

func (r *Repository) SaveProjectCIConfig(ctx context.Context, c projectci.Config, expected int) error {
	var environment []byte
	if len(c.Environment) > 0 {
		var err error
		environment, err = json.Marshal(c.Environment)
		if err != nil {
			return err
		}
	}
	row := projectCIConfigRow{SecretMode: c.SecretMode, RegistryKey: projectci.RegistryKey(c.RegistryKey), EnvironmentParameters: environment, PlatformVersion: c.PlatformVersion, ProjectID: c.ProjectID.String(), TeamID: c.TeamID.String(), Version: c.Version, ServerURL: c.ServerURL, Namespace: c.Namespace, Template: c.Template, CredentialID: c.CredentialID.String(), Enabled: c.Enabled, UpdatedAt: c.UpdatedAt}
	if expected == 0 {
		err := r.db.WithContext(ctx).Create(&row).Error
		if catalogueDuplicate(err, "PRIMARY", "project_ci_configs.project_id") {
			return projectci.ErrConflict
		}
		return err
	}
	result := r.db.WithContext(ctx).Model(&projectCIConfigRow{}).Where("project_id = ? AND team_id = ? AND version = ?", row.ProjectID, row.TeamID, expected).Updates(map[string]any{"secret_mode": row.SecretMode, "registry_key": row.RegistryKey, "environment_parameters": row.EnvironmentParameters, "platform_version": row.PlatformVersion, "version": row.Version, "server_url": row.ServerURL, "namespace": row.Namespace, "template": row.Template, "credential_id": row.CredentialID, "enabled": row.Enabled, "updated_at": row.UpdatedAt})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return projectci.ErrConflict
	}
	return nil
}

func (r *Repository) FindUsableArgoCredential(ctx context.Context, teamID, id uuid.UUID, endpoint string, now time.Time) (credential.Metadata, error) {
	var row credentialRow
	if err := r.db.WithContext(ctx).Select("id", "team_id", "owner_user_id", "ownership", "name", "kind", "endpoint", "username", "status", "created_at").Where("id = ? AND team_id = ? AND kind = ? AND status = 'active' AND endpoint = ?", id.String(), teamID.String(), credential.ArgoToken, endpoint).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return credential.Metadata{}, credential.ErrNotFound
		}
		return credential.Metadata{}, err
	}
	m := credential.Metadata{ID: id, TeamID: teamID, OwnerUserID: uuid.MustParse(row.OwnerUserID), Ownership: row.Ownership, Name: row.Name, Kind: credential.ArgoToken, Endpoint: row.Endpoint, Status: row.Status, CreatedAt: row.CreatedAt.UTC()}
	if m.Ownership != "team" {
		user, err := r.FindUser(ctx, m.OwnerUserID)
		if err != nil {
			return m, err
		}
		member, err := r.FindEffectiveMembership(ctx, m.OwnerUserID, teamID, now)
		if err != nil || !user.IsActive() || !member.Membership.Role.CanDevelop() {
			return m, credential.ErrNotFound
		}
	}
	return m, nil
}

func (r *Repository) ResolveLocalRepositoryCommit(ctx context.Context, p project.Project, branch, sha string) (string, error) {
	source := NewRepositoryBrowserSource(r, nil)
	value, err := source.ReadLocal(ctx, p)
	if err != nil || value == nil {
		return "", err
	}
	history, ok := value.Histories[branch]
	if !ok {
		return "", nil
	}
	for _, commit := range history.Commits {
		if commit.SHA == sha {
			return commit.SHA, nil
		}
	}
	return "", nil
}

func (r *Repository) CreateProjectCIRun(ctx context.Context, run projectci.Run) error {
	config, err := json.Marshal(struct {
		projectci.Config
		Manifest string `json:"manifest,omitempty"`
	}{run.Configuration, run.Configuration.Manifest})
	if err != nil {
		return err
	}
	result, err := json.Marshal(run.Result)
	if err != nil {
		return err
	}
	row := projectCIRunRow{ID: run.ID.String(), TeamID: run.TeamID.String(), ProjectID: run.ProjectID.String(), RequestedBy: run.RequestedBy.String(), Configuration: config, RepositoryURL: run.RepositoryURL, Branch: run.Branch, Commit: run.Commit, WorkflowName: run.WorkflowName, Status: run.Status, Result: result, CreatedAt: run.CreatedAt, UpdatedAt: run.UpdatedAt}
	return r.db.WithContext(ctx).Create(&row).Error
}

func mapProjectCIRun(row projectCIRunRow) (projectci.Run, error) {
	run := projectci.Run{ID: uuid.MustParse(row.ID), TeamID: uuid.MustParse(row.TeamID), ProjectID: uuid.MustParse(row.ProjectID), RequestedBy: uuid.MustParse(row.RequestedBy), RepositoryURL: row.RepositoryURL, Branch: row.Branch, Commit: row.Commit, WorkflowName: row.WorkflowName, CancelRequested: row.CancelRequested, CreatedAt: row.CreatedAt.UTC(), UpdatedAt: row.UpdatedAt.UTC()}
	var snapshot struct {
		projectci.Config
		Manifest string `json:"manifest"`
	}
	if err := json.Unmarshal(row.Configuration, &snapshot); err != nil {
		return run, err
	}
	run.Configuration = snapshot.Config
	run.Configuration.Manifest = snapshot.Manifest
	if err := json.Unmarshal(row.Result, &run.Result); err != nil {
		return run, err
	}
	run.Status = row.Status
	return run, nil
}

func (r *Repository) FindProjectCIRun(ctx context.Context, id uuid.UUID) (projectci.Run, error) {
	var row projectCIRunRow
	if err := r.db.WithContext(ctx).Where("id = ?", id.String()).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return projectci.Run{}, projectci.ErrNotFound
		}
		return projectci.Run{}, err
	}
	return mapProjectCIRun(row)
}
func (r *Repository) ListProjectCIRuns(ctx context.Context, teamID, projectID uuid.UUID) ([]projectci.Run, error) {
	return r.FilteredProjectCIRuns(ctx, teamID, projectID, uuid.Nil, uuid.Nil)
}

func (r *Repository) FilteredProjectCIRuns(ctx context.Context, teamID, projectID, planID, batchID uuid.UUID) ([]projectci.Run, error) {
	q := r.db.WithContext(ctx).Where("team_id = ? AND project_id = ?", teamID.String(), projectID.String())
	// Filter the frozen configuration before limiting, even after a plan is renamed.
	for key, id := range map[string]uuid.UUID{"plan_id": planID, "batch_id": batchID} {
		if id == uuid.Nil {
			continue
		}
		switch r.db.Dialector.Name() {
		case "postgres":
			q = q.Where("convert_from(configuration, 'UTF8')::json -> 'dockerfile' ->> ? = ?", key, id.String())
		default:
			q = q.Where("json_extract(CAST(configuration AS TEXT), ?) = ?", "$.dockerfile."+key, id.String())
		}
	}
	var rows []projectCIRunRow
	if err := q.Order("created_at DESC, id DESC").Limit(50).Find(&rows).Error; err != nil {
		return nil, err
	}
	values := make([]projectci.Run, 0, len(rows))
	for _, row := range rows {
		run, err := mapProjectCIRun(row)
		if err != nil {
			return nil, err
		}
		values = append(values, run)
	}
	return values, nil
}
func (r *Repository) CancelProjectCIRun(ctx context.Context, id uuid.UUID, now time.Time) error {
	result := r.db.WithContext(ctx).Model(&projectCIRunRow{}).Where("id = ? AND status IN ('pending','running')", id.String()).Updates(map[string]any{"cancel_requested": true, "updated_at": now})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return projectci.ErrConflict
	}
	return nil
}

func (r *Repository) ClaimProjectCI(ctx context.Context, now time.Time) (projectci.Claim, error) {
	return r.claimCIEvent(ctx, now, outbox.EventProjectCIRequested)
}

func (r *Repository) claimCIEvent(ctx context.Context, now time.Time, kind outbox.EventType) (projectci.Claim, error) {
	return r.claimEvent(ctx, now, kind, outbox.AggregateTypeProjectCI)
}

func (r *Repository) claimEvent(ctx context.Context, now time.Time, kind outbox.EventType, aggregate outbox.AggregateType) (projectci.Claim, error) {
	var claim projectci.Claim
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var event outboxRow
		query := tx.Where("event_type = ? AND aggregate_type = ?", kind, aggregate).Scopes(runtimeAvailable(now)).Order("available_at, created_at, id")
		query = dispatchableEvents(query, kind)
		if tx.Dialector.Name() != "sqlite" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"})
		}
		result := query.Limit(1).Find(&event)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return projectci.ErrNoWork
		}
		claim = projectci.Claim{MessageID: uuid.MustParse(event.ID), RunID: uuid.MustParse(event.AggregateID), Token: uuid.New()}
		return tx.Model(&outboxRow{}).Where("id = ?", event.ID).Updates(map[string]any{"status": outbox.StatusProcessing, "lease_token": claim.Token.String(), "lease_until": now.Add(time.Minute), "attempts": gorm.Expr("attempts + 1"), "updated_at": now}).Error
	})
	return claim, err
}

func (r *Repository) ObserveProjectCI(ctx context.Context, c projectci.Claim, result projectci.Result, next time.Time, now time.Time) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var event outboxRow
		query := tx.Where("id = ? AND aggregate_id = ? AND status = ? AND lease_token = ? AND lease_until >= ?", c.MessageID.String(), c.RunID.String(), outbox.StatusProcessing, c.Token.String(), now).
			Where("event_type = ? AND aggregate_type = ? AND operation_id = ?", outbox.EventProjectCIRequested, outbox.AggregateTypeProjectCI, c.RunID.String())
		if tx.Dialector.Name() != "sqlite" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := query.First(&event).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return projectci.ErrLeaseLost
			}
			return err
		}
		if result.ArtifactStatus == projectci.ArtifactCandidate {
			store := NewRepository(tx)
			run, err := store.FindProjectCIRun(ctx, c.RunID)
			if err != nil {
				return err
			}
			if path := run.CandidateRepository(&result); path != "" {
				if err := store.registerArtifact(ctx, run, result, path, now); err != nil {
					return err
				}
			}
		}
		encoded, err := json.Marshal(result)
		if err != nil || len(encoded) > 1024*1024 {
			return projectci.ErrInvalid
		}
		if err := tx.Model(&projectCIRunRow{}).Where("id = ?", c.RunID.String()).Updates(map[string]any{"status": result.Status, "result": encoded, "updated_at": now}).Error; err != nil {
			return err
		}
		state := outbox.StatusPending
		if (projectci.Run{Result: result}).Terminal() {
			state = outbox.StatusPublished
		}
		return tx.Model(&outboxRow{}).Where("id = ?", event.ID).Updates(map[string]any{"status": state, "available_at": next, "lease_token": nil, "lease_until": nil, "last_error": result.ErrorCode, "updated_at": now}).Error
	})
}

type ProjectCIStore struct {
	*Repository
	vault      *credential.Vault
	connection delivery.TargetConnection
}

func NewProjectCIStore(r *Repository, vault *credential.Vault) *ProjectCIStore {
	return &ProjectCIStore{Repository: r, vault: vault}
}

func (s *ProjectCIStore) LoadProjectCIInput(ctx context.Context, id uuid.UUID) (projectci.Input, error) {
	run, err := s.FindProjectCIRun(ctx, id)
	in := projectci.Input{Run: run}
	if err != nil {
		return in, err
	}
	in.CanDispatch = func(ctx context.Context) bool { return s.TeamDispatchAllowed(ctx, run.TeamID.String(), id.String()) }
	if !in.CanDispatch(ctx) {
		if run.WorkflowUID == "" {
			return in, projectci.ErrNoWork
		}
		in.Run.CancelRequested = false
	}
	if run.Configuration.Dockerfile != nil {
		in.CanDispatch = func(ctx context.Context) bool {
			var n int64
			err := s.db.WithContext(ctx).Table("project_ci_runs w").
				Joins("JOIN teams t ON t.id=w.team_id LEFT JOIN team_dispatch_holds h ON h.operation_id=w.id").
				Where("w.id=? AND w.team_id=? AND w.status IN ('pending','running') AND w.cancel_requested=? AND "+dispatchEnabled,
					id.String(), run.TeamID.String(), run.CancelRequested).Count(&n).Error
			return err == nil && n == 1
		}
		return in, nil
	}
	p, err := s.FindProject(ctx, run.ProjectID)
	if err != nil || p.TeamID != run.TeamID || p.Status != project.StatusActive {
		return in, projectci.ErrNotFound
	}
	// Dispatch authorization must not prevent observing or canceling an existing Workflow.
	if run.WorkflowUID == "" && !run.CancelRequested {
		if p.RepositoryURL != run.RepositoryURL {
			return in, projectci.ErrNotFound
		}
		user, err := s.FindUser(ctx, run.RequestedBy)
		if err != nil || !user.IsActive() {
			return in, projectci.ErrCredential
		}
		member, err := s.FindEffectiveMembership(ctx, run.RequestedBy, run.TeamID, time.Now().UTC())
		if err != nil || !member.Membership.Role.CanDeliver() {
			return in, projectci.ErrCredential
		}
		config, err := s.FindProjectCIConfig(ctx, p.ID)
		if err != nil || config == nil || !config.Enabled {
			return in, projectci.ErrNotConfigured
		}
	}
	if run.Configuration.PlatformVersion > 0 {
		service, err := s.SystemArgoInput(ctx)
		if err != nil {
			return in, err
		}
		if service.Run.Configuration.ServerURL != run.Configuration.ServerURL || (run.WorkflowUID == "" && !run.CancelRequested && !service.Run.Configuration.Enabled) {
			clear(service.Token)
			return in, projectci.ErrNotConfigured
		}
		in.Token = service.Token
		return in, nil
	}
	m, err := s.FindUsableArgoCredential(ctx, run.TeamID, run.Configuration.CredentialID, run.Configuration.ServerURL, time.Now().UTC())
	if err != nil {
		return in, projectci.ErrCredential
	}
	var row credentialRow
	if s.db.WithContext(ctx).Select("key_id", "ciphertext").Where("id = ? AND status = 'active'", m.ID.String()).First(&row).Error != nil {
		return in, projectci.ErrCredential
	}
	in.Token, err = s.vault.Open(m, credential.Envelope{KeyID: row.KeyID, Ciphertext: row.Ciphertext})
	if err != nil {
		return in, projectci.ErrCredential
	}
	return in, nil
}

func (s *ProjectCIStore) ProjectCICheckInput(ctx context.Context, teamID, projectID uuid.UUID) (projectci.Input, error) {
	c, err := s.FindProjectCIConfig(ctx, projectID)
	if err != nil {
		return projectci.Input{}, err
	}
	if c == nil || c.TeamID != teamID || c.PlatformVersion == 0 || !projectci.ValidCIReference(c.Template) {
		return projectci.Input{}, projectci.ErrNotConfigured
	}
	in, err := s.SystemArgoInput(ctx)
	if err != nil {
		return in, err
	}
	in.Run.Configuration.Template = c.Template
	name, _ := projectci.TeamTemplateName(c.Template)
	d, err := s.WorkflowDefinition(ctx, teamID, name)
	if err != nil {
		return in, err
	}
	if err := d.Bind(&in.Run.Configuration, nil, false); err != nil {
		return in, err
	}
	in.Run.Configuration.Environment = c.Environment
	if err := projectci.ValidateSecretRefs(ctx, s, teamID, c.Environment, c.SecretMode); err != nil {
		return in, err
	}
	p, err := s.FindProject(ctx, projectID)
	if err != nil {
		return in, err
	}
	in.Run.RepositoryURL, in.Run.Branch = p.RepositoryURL, p.DefaultBranch
	registry, err := s.FindTeamRegistry(ctx, teamID, c.RegistryKey)
	if err != nil {
		return in, err
	}
	namespace, err := s.CIRegistryNamespace(ctx, teamID)
	if err != nil {
		return in, err
	}
	projectci.ApplyTeamRegistry(&in.Run.Configuration, registry, namespace)
	return in, nil
}
