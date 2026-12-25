package persistence

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

var ErrAuditFilter = errors.New("invalid audit filter or cursor")

type AuditFilter struct {
	Viewer                   uuid.UUID
	Scope                    string // admin, team, logins, personal
	TeamID, ActorID          uuid.UUID
	User, Team, Type, Result string
	From, Until              time.Time
	Limit                    int
}

type AuditRecord struct {
	ID          string         `json:"id"`
	ActorID     string         `json:"actor_id,omitempty"`
	Actor       string         `json:"actor,omitempty"`
	TeamID      string         `json:"team_id,omitempty"`
	Team        string         `json:"team,omitempty"`
	Action      string         `json:"action"`
	TargetID    string         `json:"target_id,omitempty"`
	Result      string         `json:"result"`
	Phase       string         `json:"phase,omitempty"`
	RequestID   string         `json:"request_id,omitempty"`
	OperationID string         `json:"operation_id,omitempty"`
	IP          string         `json:"ip,omitempty"`
	Device      string         `json:"device,omitempty"`
	HTTPStatus  int            `json:"http_status,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
	Before      map[string]int `gorm:"-" json:"before,omitempty"`
	After       map[string]int `gorm:"-" json:"after,omitempty"`
}

type AuditPage struct {
	Items      []AuditRecord `json:"items"`
	NextCursor string        `json:"next_cursor,omitempty"`
}

type auditRow struct {
	AuditRecord           `gorm:"embedded"`
	SafeBefore, SafeAfter string
	Version               int
}

type auditPosition struct {
	At time.Time
	ID string
}

// Cursors intentionally expire on process restart. Authorization and every
// filter are reapplied to each source even with a valid cursor.
var auditCursorKey = func() [32]byte {
	var key [32]byte
	rand.Read(key[:])
	return key
}()

func (f AuditFilter) cursorMAC(payload []byte) []byte {
	mac := hmac.New(sha256.New, auditCursorKey[:])
	_ = json.NewEncoder(mac).Encode(f)
	mac.Write(payload)
	return mac.Sum(nil)
}

func (f AuditFilter) encode(last AuditRecord) string {
	payload, _ := json.Marshal(auditPosition{last.CreatedAt, last.ID})
	return base64.RawURLEncoding.EncodeToString(append(payload, f.cursorMAC(payload)...))
}

func (f AuditFilter) decode(cursor string) (auditPosition, error) {
	var pos auditPosition
	if cursor == "" {
		return pos, nil
	}
	if len(cursor) > 512 {
		return pos, ErrAuditFilter
	}
	buf, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || len(buf) <= sha256.Size {
		return pos, ErrAuditFilter
	}
	n := len(buf) - sha256.Size
	if !hmac.Equal(buf[n:], f.cursorMAC(buf[:n])) || json.Unmarshal(buf[:n], &pos) != nil {
		return pos, ErrAuditFilter
	}
	return pos, nil
}

// Only these scalar projections can leave a source table. In particular, do
// not deserialize command_payload, resource items, grant snapshots or hashes.
type auditSource struct {
	name, table, columns, action, result string
}

func auditSources(logins bool) []auditSource {
	sources := []auditSource{
		{"account", "account_events", "e.user_id AS target_id,e.device,e.ip,e.request_id,e.version", "e.action", "e.result"},
		{"event", "platform_audit_events", "e.target_id,e.phase,e.ip,e.request_id,e.operation_id,e.http_status", "e.action", "e.result"},
	}
	if logins {
		return sources
	}
	const access = `CASE e.outcome WHEN 'read' THEN 'succeeded' WHEN 'ok' THEN 'succeeded' WHEN 'denied' THEN 'denied' WHEN 'requested' THEN 'pending' ELSE 'failed' END`
	return append(sources,
		auditSource{"command", "operations", "e.target_user_id AS target_id,e.id AS operation_id,e.request_id", "e.type", "e.status"},
		auditSource{"team", "team_changes", "e.team_id AS target_id,e.id AS operation_id,e.request_id,e.version", "e.action", "'succeeded'"},
		auditSource{"environment", "environment_events", "e.object_id AS target_id,e.operation_id,e.phase,e.request_id", "e.action", `CASE WHEN e.phase IN ('succeeded','completed','active','deleted') THEN 'succeeded' WHEN e.phase='denied' THEN 'denied' WHEN e.phase IN ('received','accepted','creating','reclaiming','pending','dispatching') THEN 'pending' ELSE 'failed' END`},
		auditSource{"runtime", "runtime_log_access", "e.pod_uid AS target_id", "'runtime.logs'", access},
		auditSource{"telemetry", "telemetry_log_access", "e.binding_id AS target_id", "'telemetry.logs'", access},
		auditSource{"resource", "resource_log_access", "e.pod_uid AS target_id", "'resource.logs'", access},
		auditSource{"submission", "resource_submissions", "e.namespace_uid AS target_id", "'resource.change'", `CASE WHEN e.status IN ('created','updated','checked') THEN 'succeeded' WHEN e.status IN ('unknown','creating') THEN 'pending' ELSE 'failed' END`},
	)
}

func (s auditSource) query(db *gorm.DB, f AuditFilter, pos auditPosition, detail string) *gorm.DB {
	q := db.Table(s.table + " e")
	id, at, actor := "e.id", "e.created_at", "e.actor_id"
	switch s.name {
	case "command":
		actor = "e.actor_user_id"
		q = q.Where("e.type <> 'user.create' OR NOT EXISTS (SELECT 1 FROM account_events a WHERE a.id=e.id AND a.action='user.create')")
	case "environment":
		id = "e.operation_id"
	case "telemetry":
		at = "e.window_end"
	case "account", "event":
		if f.Scope == "personal" || f.Scope == "logins" {
			q = q.Where("e.action='login'")
			if s.name == "account" {
				actor = "e.user_id"
			}
		} else {
			q = q.Where("e.action<>'login'")
		}
	}
	q = q.Joins("LEFT JOIN users u ON u.id=" + actor)
	cols := s.columns + "," + id + " AS id," + at + " AS created_at," + actor + " AS actor_id,u.display_name AS actor," + s.action + " AS action," + s.result + " AS result"
	if s.name == "event" && detail != "" {
		cols += ",e.safe_before,e.safe_after"
	}
	if s.name != "account" {
		q = q.Joins("LEFT JOIN teams t ON t.id=e.team_id")
		cols += ",e.team_id,t.name AS team"
		if f.TeamID != uuid.Nil {
			q = q.Where("e.team_id=?", f.TeamID.String())
		}
		if f.Team != "" {
			q = q.Where("instr(lower(t.name),lower(?))>0 OR t.slug=?", f.Team, f.Team)
		}
	}
	if f.ActorID != uuid.Nil {
		q = q.Where(actor+"=?", f.ActorID.String())
	}
	if f.User != "" {
		q = q.Where("instr(lower(u.display_name),lower(?))>0", f.User)
	}
	if f.Type != "" {
		action := s.action
		if s.name == "team" {
			action = "('team.' || e.action)"
			if db.Dialector.Name() == "mysql" {
				action = "concat('team.',e.action)"
			}
		}
		q = q.Where("instr("+action+",?)>0", f.Type)
	}
	if f.Result != "" {
		q = q.Where(s.result+"=?", f.Result)
	}
	q = q.Where(at+">=?", f.From)
	if !f.Until.IsZero() {
		q = q.Where(at+"<?", f.Until)
	}
	order := at + " DESC," + id + " DESC"
	if s.name == "environment" {
		order += ",e.phase DESC"
	}
	if detail != "" {
		_, key, _ := strings.Cut(detail, ":")
		value, phase, _ := strings.Cut(key, ":")
		q = q.Where(id+"=?", value)
		if s.name == "environment" {
			q = q.Where("e.phase=?", phase)
		}
	} else if pos.ID != "" {
		// Merge by (time, source:id[:phase]) descending. At equal time
		// earlier sources are exhausted and later sources remain eligible.
		source, key, _ := strings.Cut(pos.ID, ":")
		value, phase, _ := strings.Cut(key, ":")
		switch {
		case s.name < source:
			q = q.Where(at+"<=?", pos.At)
		case s.name > source:
			q = q.Where(at+"<?", pos.At)
		case s.name == "environment":
			q = q.Where("(e.created_at,e.operation_id,e.phase)<(?,?,?)", pos.At, value, phase)
		default:
			q = q.Where("("+at+","+id+") < (?,?)", pos.At, value)
		}
	}
	return q.Select(cols).Order(order).Limit(f.Limit + 1)
}

var auditDevice = regexp.MustCompile(`^(Browser|Firefox|Chrome|Safari|Edge)( / (Android|iPhone|iPad|Windows|macOS|Linux))?$`)

func (row auditRow) record(source string, detail bool) AuditRecord {
	v := row.AuditRecord
	v.ID = source + ":" + v.ID
	if source == "environment" {
		v.ID += ":" + v.Phase
	}
	if source == "team" {
		v.Action = "team." + v.Action
	}
	if source == "account" && v.Action == "user.create" {
		v.OperationID = row.ID
	}
	v.CreatedAt = v.CreatedAt.UTC()
	v.ActorID, v.TeamID, v.TargetID = auditID(v.ActorID), auditID(v.TeamID), auditID(v.TargetID)
	v.RequestID, v.OperationID = auditID(v.RequestID), auditID(v.OperationID)
	if !auditDevice.MatchString(v.Device) {
		v.Device = ""
	}
	if ip := net.ParseIP(v.IP); ip == nil {
		v.IP = ""
	} else {
		v.IP = ip.String()
	}
	if detail {
		var before, after map[string]int
		if json.Unmarshal([]byte(row.SafeBefore), &before) == nil {
			v.Before = auditFields(before)
		}
		if json.Unmarshal([]byte(row.SafeAfter), &after) == nil {
			v.After = auditFields(after)
		}
		if row.Version > 0 {
			v.After = map[string]int{"version": row.Version}
		}
	}
	return v
}

func (r *Repository) PlatformAudit(ctx context.Context, f AuditFilter, cursor, detail string) (AuditPage, error) {
	page := AuditPage{Items: []AuditRecord{}}
	if f.Viewer == uuid.Nil || f.Limit < 0 || f.Limit > 100 || (cursor != "" && detail != "") || (!f.Until.IsZero() && !f.From.Before(f.Until)) {
		return page, ErrAuditFilter
	}
	if f.Limit == 0 {
		f.Limit = 50
	}
	logins := f.Scope == "personal" || f.Scope == "logins"
	switch f.Scope {
	case "team":
		if f.TeamID == uuid.Nil || f.Team != "" {
			return page, ErrAuditFilter
		}
	case "personal":
		f.ActorID = f.Viewer
	case "admin", "logins":
	default:
		return page, ErrAuditFilter
	}
	if logins && (f.TeamID != uuid.Nil || f.Team != "") {
		return page, ErrAuditFilter
	}
	pos, err := f.decode(cursor)
	if err != nil {
		return page, err
	}
	policy, err := r.RetentionSettings(ctx)
	if err != nil {
		return page, err
	}
	days := policy.AuditDays
	if logins {
		days = policy.LoginDays
	}
	if floor := time.Now().UTC().AddDate(0, 0, -days); f.From.Before(floor) {
		// Do not bind the moving retention floor into the cursor.
		return r.auditPage(ctx, f, floor, pos, detail)
	}
	return r.auditPage(ctx, f, f.From, pos, detail)
}

func (r *Repository) auditPage(ctx context.Context, f AuditFilter, from time.Time, pos auditPosition, detail string) (AuditPage, error) {
	page := AuditPage{Items: []AuditRecord{}}
	query := f
	query.From = from
	for _, s := range auditSources(f.Scope == "personal" || f.Scope == "logins") {
		if s.name == "account" && (f.TeamID != uuid.Nil || f.Team != "") {
			continue
		}
		if detail != "" && !strings.HasPrefix(detail, s.name+":") {
			continue
		}
		var rows []auditRow
		if err := s.query(r.db.WithContext(ctx), query, pos, detail).Scan(&rows).Error; err != nil {
			return AuditPage{}, err
		}
		for _, row := range rows {
			v := row.record(s.name, detail != "")
			if detail == "" || detail == v.ID {
				page.Items = append(page.Items, v)
			}
		}
	}
	if detail != "" && len(page.Items) == 0 {
		return page, gorm.ErrRecordNotFound
	}
	sort.Slice(page.Items, func(i, j int) bool {
		a, b := page.Items[i], page.Items[j]
		if a.CreatedAt.Equal(b.CreatedAt) {
			return a.ID > b.ID
		}
		return a.CreatedAt.After(b.CreatedAt)
	})
	if len(page.Items) > f.Limit {
		page.Items = page.Items[:f.Limit]
		page.NextCursor = f.encode(page.Items[f.Limit-1])
	}
	return page, nil
}
