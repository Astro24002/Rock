package persistence

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"regexp"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/account"
)

type platformAuditEvent struct {
	ID                    string  `gorm:"primaryKey;index:idx_audit_team,priority:3;index:idx_audit_actor,priority:3;index:idx_audit_time,priority:2"`
	TeamID                *string `gorm:"index:idx_audit_team,priority:1"`
	ActorID               *string `gorm:"index:idx_audit_actor,priority:1"`
	Action                string
	TargetID              *string
	Result, RequestID     string
	OperationID           *string `gorm:"uniqueIndex:uk_audit_phase"`
	Phase                 string  `gorm:"uniqueIndex:uk_audit_phase"`
	IP                    string
	HTTPStatus            int
	SafeBefore, SafeAfter string
	CreatedAt             time.Time `gorm:"index:idx_audit_team,priority:2;index:idx_audit_actor,priority:2;index:idx_audit_time,priority:1"`
}

// The older resource-log writer uses raw SQL (migration 53).
type platformAuditResourceAccess struct {
	ID                                                                   string `gorm:"primaryKey"`
	TeamID, ActorID, MembershipID, Namespace, PodUID, Container, Outcome string
	CreatedAt                                                            time.Time
}

func (platformAuditResourceAccess) TableName() string { return "resource_log_access" }

type PlatformAuditWrite struct {
	ActorID, TeamID, TargetID, OperationID uuid.UUID
	Action, Result                         string
	HTTPStatus                             int
	Before, After                          map[string]int
}

func auditFields(input map[string]int) map[string]int {
	out := make(map[string]int)
	for key, value := range input {
		switch key {
		case "version", "session_hours", "min_password_length", "max_failed_attempts", "lockout_minutes",
			"total_limit", "daily_limit", "monthly_limit", "announcement_enabled", "announcement_version",
			"logo", "favicon", "versions", "days", "deleted_days", "login_days", "audit_days",
			"logins_deleted", "events_deleted":
			out[key] = value
		}
	}
	return out
}

func auditUUID(id uuid.UUID) *string {
	if id == uuid.Nil {
		return nil
	}
	v := id.String()
	return &v
}

func auditID(value string) string {
	if id, err := uuid.Parse(value); err == nil && id != uuid.Nil {
		return id.String()
	}
	return ""
}

var auditAction = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,159}$`)

// Correlate the HTTP stage with an existing command without reading payloads.
// A conflict on a reused key is a separate rejection, not a successful replay.
func (r *Repository) RecordPlatformRequest(ctx context.Context, in PlatformAuditWrite, key string) error {
	db := r.db.WithContext(ctx)
	request := account.ClientFrom(ctx).RequestID
	if in.Action == "login" && in.HTTPStatus == 401 {
		var n int64
		if err := db.Table("account_events").Where("action='login' AND request_id=? AND created_at >= ?", request, time.Now().UTC().Add(-time.Minute)).Count(&n).Error; err != nil {
			return err
		}
		if n != 0 {
			return nil
		}
		in.Result = "failed"
	}
	if key != "" && in.ActorID != uuid.Nil && in.HTTPStatus < 400 {
		var op struct{ ID, TeamID string }
		if err := db.Table("operations").Select("id,team_id").Where("actor_user_id=? AND idempotency_key=? AND request_id=?", in.ActorID.String(), key, request).Scan(&op).Error; err != nil {
			return err
		}
		if op.ID != "" {
			in.OperationID, _ = uuid.Parse(op.ID)
			in.TeamID, _ = uuid.Parse(op.TeamID)
		}
	}
	return r.AppendPlatformAudit(ctx, in)
}

// Call on the transaction repository before committing a business change. No
// free-form changes, request bodies, paths or client headers are accepted.
func (r *Repository) AppendPlatformAudit(ctx context.Context, in PlatformAuditWrite) error {
	if !auditAction.MatchString(in.Action) {
		return errors.New("invalid audit action")
	}
	switch in.Result {
	case "":
		in.Result = "succeeded"
	case "succeeded", "failed", "denied", "pending":
	default:
		return errors.New("invalid audit outcome")
	}
	client := account.ClientFrom(ctx)
	before, _ := json.Marshal(auditFields(in.Before))
	after, _ := json.Marshal(auditFields(in.After))
	event := platformAuditEvent{
		ID: uuid.NewString(), TeamID: auditUUID(in.TeamID), ActorID: auditUUID(in.ActorID), TargetID: auditUUID(in.TargetID),
		Action: in.Action, Result: in.Result, OperationID: auditUUID(in.OperationID), Phase: "result",
		RequestID: auditID(client.RequestID), HTTPStatus: in.HTTPStatus, SafeBefore: string(before), SafeAfter: string(after), CreatedAt: time.Now().UTC(),
	}
	if ip := net.ParseIP(client.IP); ip != nil {
		event.IP = ip.String()
	}
	if in.HTTPStatus != 0 {
		event.Phase = "request"
	}
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&event).Error
}
