package persistence

import (
	"context"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/delivery"
)

type logAccess struct {
	ID                                 uuid.UUID `gorm:"primaryKey"`
	TeamID, BindingID, ActorID, PodUID uuid.UUID
	Generation                         int64
	Outcome                            string
	CreatedAt                          time.Time
}

func (logAccess) TableName() string { return "runtime_log_access" }

func (s *ProjectCIStore) RuntimeLogs(ctx context.Context, tid, bid, uid, actor uuid.UUID) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 26*time.Second)
	defer cancel()
	db := s.db.WithContext(ctx)
	var d delivery.Deployment
	err := db.Table("deployments d").Select("d.*").Joins("JOIN application_bindings b ON b.team_id=d.team_id AND b.id=d.binding_id AND b.generation=d.generation").Where("d.team_id=? AND d.binding_id=?", tid, bid).Take(&d).Error
	if err != nil {
		return "", err
	}
	audit := logAccess{ID: uuid.New(), TeamID: tid, BindingID: bid, Generation: d.Generation, ActorID: actor, PodUID: uid, CreatedAt: time.Now().UTC(), Outcome: "requested"}
	if err = db.Create(&audit).Error; err != nil {
		return "", err
	}
	allowed := func() bool {
		member, err := s.FindEffectiveMembership(ctx, actor, tid, time.Now().UTC())
		if err != nil || !member.Membership.Role.CanDeliver() {
			return false
		}
		var n int64
		return db.Model(&delivery.Binding{}).Where("team_id=? AND id=? AND generation=?", tid, bid, d.Generation).Count(&n).Error == nil && n == 1
	}
	read := func() (string, error) {
		if !allowed() {
			return "", delivery.ErrProtected
		}
		p, err := d.FrozenPlan()
		if err != nil {
			return "", delivery.ErrConflict
		}
		cfg, token, err := s.planTarget(ctx, p)
		if err != nil {
			return "", err
		}
		defer clear(token)
		logs, err := p.Logs(ctx, cfg, token, uid)
		if err != nil {
			return "", err
		}
		if !allowed() {
			return "", delivery.ErrProtected
		}
		return logs, nil
	}
	logs, err := read()
	outcome := "denied"
	if err == nil {
		outcome = "read"
	}
	if e := db.Model(&audit).Update("outcome", outcome).Error; e != nil {
		return "", e
	}
	return logs, err
}
