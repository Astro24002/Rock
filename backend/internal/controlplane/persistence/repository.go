package persistence

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/bootstrap"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/team"
)

type Repository struct {
	db *gorm.DB
}

const bootstrapLockName = "rock_control_plane_bootstrap"

// The process lock covers SQLite and the named MySQL lock covers separate bootstrap processes.
var bootstrapProcessLock sync.Mutex

func NewRepository(db *gorm.DB) *Repository { return &Repository{db: db} }

func AutoMigrateForTest(db *gorm.DB) error {
	if err := db.AutoMigrate(&userRow{}, &teamRow{}, &membershipRow{}, &platformRoleBindingRow{}, &operationRow{}, &outboxRow{}); err != nil {
		return err
	}
	return db.Exec("CREATE UNIQUE INDEX uk_memberships_one_active ON team_memberships(user_id, team_id) WHERE status = 'active'").Error
}

type ExpectedFailureError struct {
	Code string
	Err  error
}

func (e *ExpectedFailureError) Error() string { return e.Err.Error() }
func (e *ExpectedFailureError) Unwrap() error { return e.Err }

func ExpectedFailure(code string, err error) error {
	return &ExpectedFailureError{Code: code, Err: err}
}

var (
	ErrMembershipVersionConflict    = errors.New("membership version conflict")
	ErrTeamSlugAlreadyExists        = errors.New("team slug already exists")
	ErrMembershipAlreadyActive      = errors.New("membership already active")
	ErrOperationIdempotencyConflict = errors.New("operation idempotency conflict")
)

// OperationStore and TeamStore are narrow application-owned interfaces for command services.
type OperationStore interface {
	FindOperationByIdempotency(context.Context, uuid.UUID, string) (operation.Operation, error)
	CreateOperation(context.Context, operation.Operation) error
	UpdateOperationTargets(context.Context, uuid.UUID, *uuid.UUID, *uuid.UUID, time.Time) error
	UpdateOperationStatus(context.Context, uuid.UUID, operation.Status, string, time.Time) error
	CreateOutbox(context.Context, outbox.Message) error
}

type TeamStore interface {
	CreateTeam(context.Context, team.Team) error
	CreateMembership(context.Context, team.Membership) error
	RevokeMembership(context.Context, uuid.UUID, int, time.Time) (team.Membership, error)
	FindUser(context.Context, uuid.UUID) (identity.User, error)
	FindTeam(context.Context, uuid.UUID) (team.Team, error)
	FindActiveMembership(context.Context, uuid.UUID, uuid.UUID) (team.Membership, error)
	FindActiveOrAnyMembership(context.Context, uuid.UUID) (team.Membership, error)
	FindEffectivePlatformAdmin(context.Context, uuid.UUID, time.Time) (team.PlatformRoleBinding, error)
}

// CommandStore is the transaction-scoped persistence contract for command services.
type CommandStore interface {
	OperationStore
	TeamStore
}

type CommandTransactionRunner interface {
	RunCommand(context.Context, operation.Operation, func(CommandStore) error, func(CommandStore) error) (operation.Operation, error)
}

func (r *Repository) RunOperation(ctx context.Context, op operation.Operation, fn func(*Repository) error) (operation.Operation, error) {
	var expected *ExpectedFailureError
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		tr := NewRepository(tx)
		if err := tr.CreateOperation(ctx, op); err != nil {
			return err
		}
		if err := tx.SavePoint("operation_business").Error; err != nil {
			return err
		}
		if err := fn(tr); err != nil {
			if errors.As(err, &expected) {
				if rollbackErr := tx.RollbackTo("operation_business").Error; rollbackErr != nil {
					return rollbackErr
				}
				return tr.UpdateOperationStatus(ctx, op.ID, operation.StatusFailed, expected.Code, op.UpdatedAt)
			}
			return err
		}
		return nil
	})
	if err != nil {
		return operation.Operation{}, err
	}
	got, findErr := r.findOperation(ctx, op.ID)
	if findErr != nil {
		return operation.Operation{}, findErr
	}
	if expected != nil {
		return got, expected
	}
	return got, nil
}

func (r *Repository) RunCommand(ctx context.Context, op operation.Operation, prepare, fn func(CommandStore) error) (operation.Operation, error) {
	for attempt := 0; attempt < 5; attempt++ {
		got, err := r.runCommand(ctx, op, prepare, fn)
		if !isRetryableTransactionError(err) || attempt == 4 {
			return got, err
		}
		time.Sleep(time.Duration(attempt+1) * 5 * time.Millisecond)
	}
	return operation.Operation{}, errors.New("unreachable command transaction retry")
}

func (r *Repository) runCommand(ctx context.Context, op operation.Operation, prepare, fn func(CommandStore) error) (operation.Operation, error) {
	var expected *ExpectedFailureError
	var replay operation.Operation
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		tr := NewRepository(tx)
		existing, err := tr.FindOperationByIdempotency(ctx, op.ActorUserID, op.IdempotencyKey)
		if err == nil {
			if existing.CommandHash != op.CommandHash {
				return ErrOperationIdempotencyConflict
			}
			replay = existing
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := tr.CreateOperation(ctx, op); err != nil {
			return err
		}
		if err := prepare(tr); err != nil {
			if errors.As(err, &expected) {
				return tr.UpdateOperationStatus(ctx, op.ID, operation.StatusFailed, expected.Code, op.UpdatedAt)
			}
			return err
		}
		if err := tx.SavePoint("command_business").Error; err != nil {
			return err
		}
		if err := fn(tr); err != nil {
			if errors.As(err, &expected) {
				if rollbackErr := tx.RollbackTo("command_business").Error; rollbackErr != nil {
					return rollbackErr
				}
				return tr.UpdateOperationStatus(ctx, op.ID, operation.StatusFailed, expected.Code, op.UpdatedAt)
			}
			return err
		}
		return nil
	})
	if isOperationIdempotencyKeyError(err) {
		existing, findErr := r.FindOperationByIdempotency(ctx, op.ActorUserID, op.IdempotencyKey)
		if findErr != nil {
			return operation.Operation{}, findErr
		}
		if existing.CommandHash != op.CommandHash {
			return operation.Operation{}, ErrOperationIdempotencyConflict
		}
		return existing, nil
	}
	if err != nil {
		return operation.Operation{}, err
	}
	if replay.ID != uuid.Nil {
		return replay, nil
	}
	got, findErr := r.findOperation(ctx, op.ID)
	if findErr != nil {
		return operation.Operation{}, findErr
	}
	if expected != nil {
		return got, expected
	}
	return got, nil
}

func (r *Repository) Ping(ctx context.Context) error {
	sqlDB, err := r.db.DB()
	if err != nil {
		return err
	}
	return sqlDB.PingContext(ctx)
}

func (r *Repository) ApplyBootstrap(ctx context.Context, seed bootstrap.Seed) (bootstrap.Result, error) {
	var result bootstrap.Result
	bootstrapProcessLock.Lock()
	defer bootstrapProcessLock.Unlock()

	apply := func(db *gorm.DB) error {
		return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			empty, err := identitySchemaEmpty(tx)
			if err != nil {
				return err
			}
			if !empty {
				return bootstrap.ErrSchemaNotEmpty
			}

			user := rowFromUser(seed.User)
			if err := tx.Create(&user).Error; err != nil {
				return fmt.Errorf("create bootstrap user: %w", err)
			}
			teamRecord := rowFromTeam(seed.Team)
			if err := tx.Create(&teamRecord).Error; err != nil {
				return fmt.Errorf("create bootstrap team: %w", err)
			}
			membership := rowFromMembership(seed.Membership)
			if err := tx.Omit("Team", "User").Create(&membership).Error; err != nil {
				return fmt.Errorf("create bootstrap membership: %w", err)
			}

			result = bootstrap.Result{UserID: seed.User.ID, TeamID: seed.Team.ID, MembershipID: seed.Membership.ID}
			if seed.PlatformRoleBinding != nil {
				binding := rowFromPlatformRole(*seed.PlatformRoleBinding)
				if err := tx.Omit("User").Create(&binding).Error; err != nil {
					return fmt.Errorf("create bootstrap platform role: %w", err)
				}
				id := seed.PlatformRoleBinding.ID
				result.PlatformRoleBindingID = &id
			}
			return nil
		})
	}

	db := r.db.WithContext(ctx)
	var err error
	if db.Dialector.Name() == "mysql" {
		err = db.Connection(func(conn *gorm.DB) (err error) {
			var acquired sql.NullInt64
			row := conn.Raw("SELECT GET_LOCK(?, ?)", bootstrapLockName, 10).Row()
			if err := row.Scan(&acquired); err != nil {
				return fmt.Errorf("acquire bootstrap lock: %w", err)
			}
			if !acquired.Valid || acquired.Int64 != 1 {
				return errors.New("control plane bootstrap lock is unavailable")
			}
			defer func() {
				if releaseErr := conn.Exec("SELECT RELEASE_LOCK(?)", bootstrapLockName).Error; err == nil && releaseErr != nil {
					err = fmt.Errorf("release bootstrap lock: %w", releaseErr)
				}
			}()
			return apply(conn)
		})
	} else {
		err = apply(db)
	}
	if err != nil {
		return bootstrap.Result{}, err
	}
	return result, nil
}

func identitySchemaEmpty(db *gorm.DB) (bool, error) {
	for _, table := range []string{"users", "teams", "team_memberships", "platform_role_bindings"} {
		var count int64
		if err := db.Table(table).Count(&count).Error; err != nil {
			return false, fmt.Errorf("count %s: %w", table, err)
		}
		if count != 0 {
			return false, nil
		}
	}
	return true, nil
}

func (r *Repository) FindUser(ctx context.Context, id uuid.UUID) (identity.User, error) {
	var row userRow
	err := r.db.WithContext(ctx).Where("id = ?", id.String()).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return identity.User{}, identity.ErrUserNotFound
	}
	if err != nil {
		return identity.User{}, fmt.Errorf("find user: %w", err)
	}
	return mapUser(row)
}

func (r *Repository) CreateOperation(ctx context.Context, value operation.Operation) error {
	row, err := rowFromOperation(value)
	if err != nil {
		return err
	}
	return r.db.WithContext(ctx).Omit("Actor", "Team", "TargetUser").Create(&row).Error
}

func (r *Repository) FindOperationByIdempotency(ctx context.Context, actorID uuid.UUID, key string) (operation.Operation, error) {
	var row operationRow
	err := r.db.WithContext(ctx).Where("actor_user_id = ? AND idempotency_key = ?", actorID.String(), key).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return operation.Operation{}, gorm.ErrRecordNotFound
	}
	if err != nil {
		return operation.Operation{}, fmt.Errorf("find operation: %w", err)
	}
	return mapOperation(row)
}

func (r *Repository) findOperation(ctx context.Context, id uuid.UUID) (operation.Operation, error) {
	var row operationRow
	if err := r.db.WithContext(ctx).First(&row, "id = ?", id.String()).Error; err != nil {
		return operation.Operation{}, err
	}
	return mapOperation(row)
}

func (r *Repository) UpdateOperationStatus(ctx context.Context, id uuid.UUID, status operation.Status, errorCode string, at time.Time) error {
	var row operationRow
	if err := r.db.WithContext(ctx).First(&row, "id = ?", id.String()).Error; err != nil {
		return err
	}
	value, err := mapOperation(row)
	if err != nil {
		return err
	}
	value.Status, value.ErrorCode, value.UpdatedAt = status, errorCode, at.UTC()
	if err := value.Validate(); err != nil {
		return fmt.Errorf("validate operation status: %w", err)
	}
	result := r.db.WithContext(ctx).Model(&operationRow{}).Where("id = ?", id.String()).Updates(map[string]any{"status": string(status), "error_code": errorCode, "updated_at": at.UTC()})
	if result.Error != nil {
		return fmt.Errorf("update operation status: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func (r *Repository) UpdateOperationTargets(ctx context.Context, id uuid.UUID, teamID, targetUserID *uuid.UUID, at time.Time) error {
	values := map[string]any{"team_id": nil, "target_user_id": nil, "updated_at": at.UTC()}
	if teamID != nil {
		values["team_id"] = teamID.String()
	}
	if targetUserID != nil {
		values["target_user_id"] = targetUserID.String()
	}
	result := r.db.WithContext(ctx).Model(&operationRow{}).Where("id = ?", id.String()).Updates(values)
	if result.Error != nil {
		return fmt.Errorf("update operation targets: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func (r *Repository) CreateOutbox(ctx context.Context, value outbox.Message) error {
	row, err := rowFromOutbox(value)
	if err != nil {
		return err
	}
	return r.db.WithContext(ctx).Omit("Operation").Create(&row).Error
}

func (r *Repository) CreateTeam(ctx context.Context, value team.Team) error {
	row := rowFromTeam(value)
	err := r.db.WithContext(ctx).Create(&row).Error
	if isTeamSlugDuplicateError(err) {
		return ErrTeamSlugAlreadyExists
	}
	return err
}

func (r *Repository) CreateMembership(ctx context.Context, value team.Membership) error {
	row := rowFromMembership(value)
	err := r.db.WithContext(ctx).Omit("Team", "User").Create(&row).Error
	if isActiveMembershipKeyError(err) {
		return ErrMembershipAlreadyActive
	}
	return err
}

func isOperationIdempotencyKeyError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	duplicate := strings.Contains(message, "unique") || strings.Contains(message, "duplicate")
	return duplicate && (strings.Contains(message, "uk_operations_actor_key") ||
		(strings.Contains(message, "operations") && strings.Contains(message, "idempotency")))
}

func isTeamSlugDuplicateError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	duplicate := strings.Contains(message, "unique") || strings.Contains(message, "duplicate")
	return duplicate && (strings.Contains(message, "uk_teams_slug") || strings.Contains(message, "teams.slug"))
}

func isActiveMembershipKeyError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	duplicate := strings.Contains(message, "unique") || strings.Contains(message, "duplicate")
	return duplicate && (strings.Contains(message, "uk_memberships_one_active") ||
		(strings.Contains(message, "team_memberships") && strings.Contains(message, "user_id") && strings.Contains(message, "team_id")))
}

func isRetryableTransactionError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "database is locked") || strings.Contains(message, "database table is locked")
}

func (r *Repository) FindTeam(ctx context.Context, id uuid.UUID) (team.Team, error) {
	var row teamRow
	err := r.db.WithContext(ctx).First(&row, "id = ?", id.String()).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return team.Team{}, gorm.ErrRecordNotFound
	}
	if err != nil {
		return team.Team{}, fmt.Errorf("find team: %w", err)
	}
	return mapTeam(row)
}

func (r *Repository) FindActiveMembership(ctx context.Context, userID, teamID uuid.UUID) (team.Membership, error) {
	var row membershipRow
	err := r.db.WithContext(ctx).Where("user_id = ? AND team_id = ? AND status = ?", userID.String(), teamID.String(), string(team.MembershipStatusActive)).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return team.Membership{}, gorm.ErrRecordNotFound
	}
	if err != nil {
		return team.Membership{}, fmt.Errorf("find active membership: %w", err)
	}
	return mapMembership(row)
}

func (r *Repository) FindActiveMembershipByID(ctx context.Context, id uuid.UUID) (team.Membership, error) {
	var row membershipRow
	err := r.db.WithContext(ctx).Where("id = ? AND status = ?", id.String(), string(team.MembershipStatusActive)).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return team.Membership{}, gorm.ErrRecordNotFound
	}
	if err != nil {
		return team.Membership{}, fmt.Errorf("find active membership: %w", err)
	}
	return mapMembership(row)
}

func (r *Repository) RevokeMembership(ctx context.Context, id uuid.UUID, expectedVersion int, at time.Time) (team.Membership, error) {
	result := r.db.WithContext(ctx).Model(&membershipRow{}).
		Where("id = ? AND version = ? AND status = ?", id.String(), expectedVersion, string(team.MembershipStatusActive)).
		Updates(map[string]any{"status": string(team.MembershipStatusRevoked), "version": expectedVersion + 1, "updated_at": at.UTC()})
	if result.Error != nil {
		return team.Membership{}, fmt.Errorf("revoke membership: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return team.Membership{}, ErrMembershipVersionConflict
	}
	return r.FindActiveOrAnyMembership(ctx, id)
}

func (r *Repository) FindActiveOrAnyMembership(ctx context.Context, id uuid.UUID) (team.Membership, error) {
	var row membershipRow
	if err := r.db.WithContext(ctx).First(&row, "id = ?", id.String()).Error; err != nil {
		return team.Membership{}, err
	}
	return mapMembership(row)
}

func (r *Repository) FindEffectivePlatformAdmin(ctx context.Context, userID uuid.UUID, now time.Time) (team.PlatformRoleBinding, error) {
	var row platformRoleBindingRow
	err := r.db.WithContext(ctx).Joins("JOIN users ON users.id = platform_role_bindings.user_id").
		Where("platform_role_bindings.user_id = ? AND platform_role_bindings.role = ? AND platform_role_bindings.scope = ? AND platform_role_bindings.status = ?", userID.String(), string(team.PlatformRoleAdmin), string(team.PlatformScopePlatform), string(team.BindingStatusActive)).
		Where("users.status = ? AND platform_role_bindings.effective_at <= ? AND (platform_role_bindings.expires_at IS NULL OR platform_role_bindings.expires_at > ?)", string(identity.UserStatusActive), now.UTC(), now.UTC()).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return team.PlatformRoleBinding{}, team.ErrPlatformRoleRequired
	}
	if err != nil {
		return team.PlatformRoleBinding{}, fmt.Errorf("find effective platform admin: %w", err)
	}
	return mapPlatformRole(row)
}

func (r *Repository) ListEffectiveMemberships(ctx context.Context, userID uuid.UUID, now time.Time) ([]team.MembershipContext, error) {
	var rows []membershipRow
	err := effectiveMembershipQuery(r.db.WithContext(ctx), userID, now).
		Order("teams.slug ASC").
		Preload("Team").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list effective memberships: %w", err)
	}

	result := make([]team.MembershipContext, 0, len(rows))
	for i := range rows {
		mapped, err := mapMembershipContext(rows[i])
		if err != nil {
			return nil, err
		}
		result = append(result, mapped)
	}
	return result, nil
}

func (r *Repository) FindEffectiveMembership(ctx context.Context, userID, teamID uuid.UUID, now time.Time) (team.MembershipContext, error) {
	var row membershipRow
	err := effectiveMembershipQuery(r.db.WithContext(ctx), userID, now).
		Where("team_memberships.team_id = ?", teamID.String()).
		Preload("Team").
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return team.MembershipContext{}, team.ErrAccessDenied
	}
	if err != nil {
		return team.MembershipContext{}, fmt.Errorf("find effective membership: %w", err)
	}
	return mapMembershipContext(row)
}

func effectiveMembershipQuery(db *gorm.DB, userID uuid.UUID, now time.Time) *gorm.DB {
	return db.Model(&membershipRow{}).
		Select("team_memberships.*").
		Joins("JOIN users ON users.id = team_memberships.user_id").
		Joins("JOIN teams ON teams.id = team_memberships.team_id").
		Where("team_memberships.user_id = ?", userID.String()).
		Where("users.status = ?", string(identity.UserStatusActive)).
		Where("teams.status = ?", string(team.TeamStatusActive)).
		Where("team_memberships.status = ?", string(team.MembershipStatusActive)).
		Where("team_memberships.effective_at <= ?", now.UTC()).
		Where("team_memberships.expires_at IS NULL OR team_memberships.expires_at > ?", now.UTC())
}

func mapUser(row userRow) (identity.User, error) {
	id, err := uuid.Parse(row.ID)
	if err != nil {
		return identity.User{}, fmt.Errorf("invalid stored user id: %w", err)
	}
	return identity.User{
		ID: id, Email: normalizeEmail(row.Email), DisplayName: row.DisplayName,
		Status: identity.UserStatus(row.Status), ProfileVersion: row.ProfileVersion,
		CreatedAt: row.CreatedAt.UTC(), UpdatedAt: row.UpdatedAt.UTC(),
	}, nil
}

func mapMembershipContext(row membershipRow) (team.MembershipContext, error) {
	membershipID, err := uuid.Parse(row.ID)
	if err != nil {
		return team.MembershipContext{}, fmt.Errorf("invalid stored membership id: %w", err)
	}
	teamID, err := uuid.Parse(row.TeamID)
	if err != nil {
		return team.MembershipContext{}, fmt.Errorf("invalid stored team id: %w", err)
	}
	userID, err := uuid.Parse(row.UserID)
	if err != nil {
		return team.MembershipContext{}, fmt.Errorf("invalid stored membership user id: %w", err)
	}
	return team.MembershipContext{
		Team: team.Team{
			ID: teamID, Slug: row.Team.Slug, Name: row.Team.Name, Status: team.TeamStatus(row.Team.Status),
			ConfigVersion: row.Team.ConfigVersion, CreatedAt: row.Team.CreatedAt.UTC(), UpdatedAt: row.Team.UpdatedAt.UTC(),
		},
		Membership: team.Membership{
			ID: membershipID, TeamID: teamID, UserID: userID, Role: team.Role(row.Role), Status: team.MembershipStatus(row.Status),
			EffectiveAt: row.EffectiveAt.UTC(), ExpiresAt: utcPointer(row.ExpiresAt), Source: row.Source, Version: row.Version,
			CreatedAt: row.CreatedAt.UTC(), UpdatedAt: row.UpdatedAt.UTC(),
		},
	}, nil
}

func utcPointer(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	utc := value.UTC()
	return &utc
}

func normalizeEmail(value string) string { return strings.ToLower(strings.TrimSpace(value)) }

func rowFromUser(value identity.User) userRow {
	return userRow{
		ID: value.ID.String(), Email: normalizeEmail(value.Email), DisplayName: value.DisplayName,
		Status: string(value.Status), ProfileVersion: value.ProfileVersion,
		CreatedAt: value.CreatedAt.UTC(), UpdatedAt: value.UpdatedAt.UTC(),
	}
}

func rowFromTeam(value team.Team) teamRow {
	return teamRow{
		ID: value.ID.String(), Slug: value.Slug, Name: value.Name, Status: string(value.Status),
		ConfigVersion: value.ConfigVersion, CreatedAt: value.CreatedAt.UTC(), UpdatedAt: value.UpdatedAt.UTC(),
	}
}

func rowFromMembership(value team.Membership) membershipRow {
	return membershipRow{
		ID: value.ID.String(), TeamID: value.TeamID.String(), UserID: value.UserID.String(), Role: string(value.Role),
		Status: string(value.Status), EffectiveAt: value.EffectiveAt.UTC(), ExpiresAt: utcPointer(value.ExpiresAt),
		Source: value.Source, Version: value.Version, CreatedAt: value.CreatedAt.UTC(), UpdatedAt: value.UpdatedAt.UTC(),
	}
}

func rowFromPlatformRole(value team.PlatformRoleBinding) platformRoleBindingRow {
	return platformRoleBindingRow{
		ID: value.ID.String(), UserID: value.UserID.String(), Role: string(value.Role), Scope: string(value.Scope),
		EffectiveAt: value.EffectiveAt.UTC(), ExpiresAt: utcPointer(value.ExpiresAt), GrantReference: value.GrantReference,
		Status: string(value.Status), Version: value.Version, CreatedAt: value.CreatedAt.UTC(), UpdatedAt: value.UpdatedAt.UTC(),
	}
}

func rowFromOperation(value operation.Operation) (operationRow, error) {
	row := operationRow{ID: value.ID.String(), Type: string(value.Type), Status: string(value.Status), ActorUserID: value.ActorUserID.String(), ScopeType: string(value.ScopeType), RequestID: value.RequestID, IdempotencyKey: value.IdempotencyKey, CommandHash: append([]byte(nil), value.CommandHash[:]...), CommandPayload: value.CommandPayload, ErrorCode: value.ErrorCode, CreatedAt: value.CreatedAt.UTC(), UpdatedAt: value.UpdatedAt.UTC()}
	if value.TeamID != nil {
		id := value.TeamID.String()
		row.TeamID = &id
	}
	if value.TargetUserID != nil {
		id := value.TargetUserID.String()
		row.TargetUserID = &id
	}
	return row, nil
}

func rowFromOutbox(value outbox.Message) (outboxRow, error) {
	status := value.Status
	if status == "" {
		status = outbox.StatusPending
	}
	availableAt := value.AvailableAt
	if availableAt.IsZero() {
		availableAt = value.CreatedAt
	}
	return outboxRow{ID: value.ID.String(), OperationID: value.OperationID.String(), EventType: string(value.EventType), AggregateType: string(value.AggregateType), AggregateID: value.AggregateID.String(), Payload: value.Payload, Status: string(status), Attempts: value.Attempts, AvailableAt: availableAt.UTC(), LastError: value.LastError, CreatedAt: value.CreatedAt.UTC(), UpdatedAt: value.UpdatedAt.UTC()}, nil
}

func mapOperation(row operationRow) (operation.Operation, error) {
	actorID, err := uuid.Parse(row.ActorUserID)
	if err != nil {
		return operation.Operation{}, fmt.Errorf("invalid stored actor id: %w", err)
	}
	id, err := uuid.Parse(row.ID)
	if err != nil {
		return operation.Operation{}, fmt.Errorf("invalid stored operation id: %w", err)
	}
	value := operation.Operation{ID: id, Type: operation.Type(row.Type), Status: operation.Status(row.Status), ActorUserID: actorID, ScopeType: operation.ScopeType(row.ScopeType), RequestID: row.RequestID, IdempotencyKey: row.IdempotencyKey, ErrorCode: row.ErrorCode, CreatedAt: row.CreatedAt.UTC(), UpdatedAt: row.UpdatedAt.UTC(), CommandPayload: append([]byte(nil), row.CommandPayload...)}
	copy(value.CommandHash[:], row.CommandHash)
	if row.TeamID != nil {
		id, err := uuid.Parse(*row.TeamID)
		if err != nil {
			return operation.Operation{}, fmt.Errorf("invalid stored operation team id: %w", err)
		}
		value.TeamID = &id
	}
	if row.TargetUserID != nil {
		id, err := uuid.Parse(*row.TargetUserID)
		if err != nil {
			return operation.Operation{}, fmt.Errorf("invalid stored operation target user id: %w", err)
		}
		value.TargetUserID = &id
	}
	if err := value.Validate(); err != nil {
		return operation.Operation{}, fmt.Errorf("invalid stored operation: %w", err)
	}
	return value, nil
}

func mapTeam(row teamRow) (team.Team, error) {
	id, err := uuid.Parse(row.ID)
	if err != nil {
		return team.Team{}, fmt.Errorf("invalid stored team id: %w", err)
	}
	return team.Team{ID: id, Slug: row.Slug, Name: row.Name, Status: team.TeamStatus(row.Status), ConfigVersion: row.ConfigVersion, CreatedAt: row.CreatedAt.UTC(), UpdatedAt: row.UpdatedAt.UTC()}, nil
}

func mapMembership(row membershipRow) (team.Membership, error) {
	id, err := uuid.Parse(row.ID)
	if err != nil {
		return team.Membership{}, fmt.Errorf("invalid stored membership id: %w", err)
	}
	teamID, err := uuid.Parse(row.TeamID)
	if err != nil {
		return team.Membership{}, fmt.Errorf("invalid stored membership team id: %w", err)
	}
	userID, err := uuid.Parse(row.UserID)
	if err != nil {
		return team.Membership{}, fmt.Errorf("invalid stored membership user id: %w", err)
	}
	return team.Membership{ID: id, TeamID: teamID, UserID: userID, Role: team.Role(row.Role), Status: team.MembershipStatus(row.Status), EffectiveAt: row.EffectiveAt.UTC(), ExpiresAt: utcPointer(row.ExpiresAt), Source: row.Source, Version: row.Version, CreatedAt: row.CreatedAt.UTC(), UpdatedAt: row.UpdatedAt.UTC()}, nil
}

func mapPlatformRole(row platformRoleBindingRow) (team.PlatformRoleBinding, error) {
	id, err := uuid.Parse(row.ID)
	if err != nil {
		return team.PlatformRoleBinding{}, fmt.Errorf("invalid stored platform role id: %w", err)
	}
	userID, err := uuid.Parse(row.UserID)
	if err != nil {
		return team.PlatformRoleBinding{}, fmt.Errorf("invalid stored platform role user id: %w", err)
	}
	return team.PlatformRoleBinding{ID: id, UserID: userID, Role: team.PlatformRole(row.Role), Scope: team.PlatformScope(row.Scope), EffectiveAt: row.EffectiveAt.UTC(), ExpiresAt: utcPointer(row.ExpiresAt), GrantReference: row.GrantReference, Status: team.BindingStatus(row.Status), Version: row.Version, CreatedAt: row.CreatedAt.UTC(), UpdatedAt: row.UpdatedAt.UTC()}, nil
}
