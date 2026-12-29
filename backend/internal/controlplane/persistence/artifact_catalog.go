package persistence

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/artifact"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/verification"
)

func originQuery(db *gorm.DB, q artifact.Query) *gorm.DB {
	rows := db.Model(&artifactOriginRow{}).Where("team_id = ?", q.TeamID.String())
	if q.ProjectID != uuid.Nil {
		rows = rows.Where("project_id = ?", q.ProjectID.String())
	}
	if q.RunID != uuid.Nil {
		rows = rows.Where("run_id = ?", q.RunID.String())
	}
	if q.RegistryKey != "" {
		rows = rows.Where("registry_key = ?", q.RegistryKey)
	}
	return rows
}

func artifactPage(db *gorm.DB, q artifact.Query) (*gorm.DB, error) {
	if q.Limit < 1 || q.Limit > 100 {
		return nil, projectci.ErrInvalid
	}
	if q.Cursor != uuid.Nil {
		var anchor artifact.Image
		err := db.Session(&gorm.Session{}).Select("id, created_at").Where("id=?", q.Cursor.String()).Take(&anchor).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, projectci.ErrInvalid
		}
		if err != nil {
			return nil, err
		}
		db = db.Where("created_at < ? OR (created_at = ? AND id < ?)", anchor.CreatedAt, anchor.CreatedAt, anchor.ID)
	}
	return db.Order("created_at DESC, id DESC").Limit(q.Limit + 1), nil
}

func (r *Repository) ListArtifacts(ctx context.Context, q artifact.Query) (artifact.Page, error) {
	page := artifact.Page{Items: []artifact.Image{}}
	db := r.db.WithContext(ctx)
	rows := db.Model(&artifactRow{}).Where("team_id = ? AND id IN (?)", q.TeamID.String(), originQuery(db, q).Select("artifact_id"))
	if q.Digest != "" {
		rows = rows.Where("digest = ?", q.Digest)
	}
	rows, err := artifactPage(rows, q)
	if err != nil {
		return page, err
	}
	if err = rows.Find(&page.Items).Error; err != nil {
		return page, err
	}
	if len(page.Items) > q.Limit {
		page.Items = page.Items[:q.Limit]
		page.Next = page.Items[q.Limit-1].ID
	}
	return page, nil
}

func (r *Repository) ArtifactDetail(ctx context.Context, q artifact.Query) (artifact.Detail, error) {
	page := artifact.Detail{Origins: []artifact.Origin{}}
	db := r.db.WithContext(ctx)
	image := db.Model(&artifactRow{}).Where("team_id=? AND id=?", q.TeamID.String(), q.ArtifactID.String())
	if q.Digest != "" {
		image = image.Where("digest=?", q.Digest)
	}
	err := image.Take(&page.Image).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return page, projectci.ErrNotFound
	}
	if err != nil {
		return page, err
	}
	return r.originPage(ctx, q, page)
}

func (r *Repository) ProjectOrigins(ctx context.Context, q artifact.Query) (artifact.Detail, error) {
	if q.ProjectID == uuid.Nil {
		return artifact.Detail{}, projectci.ErrInvalid
	}
	page, err := r.originPage(ctx, q, artifact.Detail{Origins: []artifact.Origin{}})
	if err != nil || len(page.Origins) == 0 {
		return page, err
	}
	// A template can serve several pipelines. Resolve their names from the
	// original run, never from the current plan or the container directory.
	ids := make([]string, 0, len(page.Origins))
	for _, origin := range page.Origins {
		ids = append(ids, origin.RunID)
	}
	var rows []projectCIRunRow
	if err = r.db.WithContext(ctx).Select("id", "configuration").
		Where("team_id = ? AND project_id = ? AND id IN ?", q.TeamID.String(), q.ProjectID.String(), ids).
		Find(&rows).Error; err != nil {
		return artifact.Detail{}, err
	}
	builds := make(map[string]*projectci.DockerfileBuild, len(rows))
	for _, row := range rows {
		var config projectci.Config
		if json.Unmarshal(row.Configuration, &config) == nil && config.Dockerfile != nil && config.Dockerfile.PlanID != "" {
			builds[row.ID] = config.Dockerfile
		}
	}
	for i := range page.Origins {
		o := &page.Origins[i]
		if build := builds[o.RunID]; build != nil {
			o.PlanName, o.PlanVersion = build.PlanName, build.PlanVersion
		}
	}
	return page, nil
}

func (r *Repository) originPage(ctx context.Context, q artifact.Query, page artifact.Detail) (artifact.Detail, error) {
	db := r.db.WithContext(ctx)
	base := originQuery(db, q)
	if page.ID != "" {
		base = base.Where("artifact_id=?", page.ID)
	}
	rows, err := artifactPage(base, q)
	if err != nil {
		return page, err
	}
	if err = rows.Select(`artifact_origins.*,
		(SELECT p.name FROM projects p WHERE p.team_id=artifact_origins.team_id AND p.id=artifact_origins.project_id) AS project_name,
		(SELECT a.digest FROM artifacts a WHERE a.team_id=artifact_origins.team_id AND a.id=artifact_origins.artifact_id) AS digest`).Find(&page.Origins).Error; err != nil {
		return page, err
	}
	if len(page.Origins) > q.Limit {
		page.Origins = page.Origins[:q.Limit]
		page.Next = page.Origins[q.Limit-1].ID
	}
	if len(page.Origins) == 0 {
		return page, nil
	}
	ids := make([]string, 0, len(page.Origins))
	for _, o := range page.Origins {
		ids = append(ids, o.ID)
	}
	var records []verification.Record
	if err = db.Table("verifications AS v").Where("v.team_id=? AND v.origin_id IN ? AND v.id=(SELECT latest.id FROM verifications latest WHERE latest.team_id=v.team_id AND latest.origin_id=v.origin_id ORDER BY latest.created_at DESC, latest.id DESC LIMIT 1)", q.TeamID.String(), ids).Find(&records).Error; err != nil {
		return page, err
	}
	latest := map[string]*verification.Record{}
	for i := range records {
		latest[records[i].OriginID] = &records[i]
	}
	now := time.Now().UTC()
	for i := range page.Origins {
		o := &page.Origins[i]
		policy := r.VerificationPolicies[o.ProjectID]
		if policy.TeamID == q.TeamID {
			o.PolicyVersion = policy.Version
		}
		o.Verification = "not_run"
		o.Latest = latest[o.ID]
		if o.Latest != nil {
			o.Verification = o.Latest.Status
		}
		o.ReleaseBlocker = o.Reason
		if o.Availability == "available" {
			o.ReleaseBlocker = "VERIFICATION_REQUIRED"
			if o.PolicyVersion == 0 {
				o.ReleaseBlocker = "POLICY_REQUIRED"
			} else if v := o.Latest; v != nil {
				o.ReleaseBlocker = v.Blocker(policy, now)
				if o.ReleaseBlocker == "" && !r.VerificationAllowed(ctx, *v, now) {
					o.ReleaseBlocker = "ACCESS_CHANGED"
				}
			}
		} else if o.Reason == "" {
			o.ReleaseBlocker = "CHECK_REQUIRED"
		}
	}
	return page, nil
}
