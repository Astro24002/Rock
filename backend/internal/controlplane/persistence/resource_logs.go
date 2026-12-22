package persistence

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

func (s *ProjectCIStore) BeginResourceLog(ctx context.Context, team, actor, membership, pod uuid.UUID, ns, container string) (uuid.UUID, error) {
	id := uuid.New()
	err := s.db.WithContext(ctx).Exec(`INSERT INTO resource_log_access
		(id,team_id,actor_id,membership_id,namespace,pod_uid,container,outcome,created_at)
		VALUES (?,?,?,?,?,?,?,'requested',?)`, id, team, actor, membership, ns, pod, container, time.Now().UTC()).Error
	return id, err
}

func (s *ProjectCIStore) FinishResourceLog(ctx context.Context, id uuid.UUID, read bool) error {
	outcome := "denied"
	if read {
		outcome = "read"
	}
	result := s.db.WithContext(ctx).Exec(`UPDATE resource_log_access SET outcome=? WHERE id=? AND outcome='requested'`, outcome, id)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("missing pending resource log audit")
	}
	return nil
}
