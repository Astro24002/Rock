package persistence

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/application"
	"rock/internal/controlplane/verification"
)

type releaseRow struct {
	ID                 uuid.UUID `gorm:"primaryKey"`
	TeamID             uuid.UUID `gorm:"uniqueIndex:uk_revision"`
	ApplicationID      uuid.UUID `gorm:"uniqueIndex:uk_revision"`
	ApplicationVersion int
	Revision           int `gorm:"uniqueIndex:uk_revision"`
	Baseline           int
	ContentHash        string
	CreatedBy          uuid.UUID
	CreatedAt          time.Time
}

func (releaseRow) TableName() string { return "releases" }

type releaseComponentRow struct {
	TeamID, ApplicationID    uuid.UUID
	ApplicationVersion       int
	ReleaseID                uuid.UUID `gorm:"primaryKey"`
	ComponentID              uuid.UUID `gorm:"primaryKey"`
	OriginID, VerificationID uuid.UUID
	Image                    string
}

func (releaseComponentRow) TableName() string { return "release_components" }

func (r *Repository) FindRelease(ctx context.Context, teamID, appID uuid.UUID, revision int) (application.Release, error) {
	db := r.db.WithContext(ctx)
	var head releaseRow
	q := db.Where("team_id=? AND application_id=?", teamID, appID)
	if revision > 0 {
		q = q.Where("revision=?", revision)
	}
	if err := q.Order("revision DESC").Take(&head).Error; err != nil {
		return application.Release{}, err
	}
	a, err := r.FindApplication(ctx, teamID, appID, head.ApplicationVersion)
	if err != nil {
		return application.Release{}, err
	}
	var rows []releaseComponentRow
	if err = db.Where("team_id=? AND release_id=?", teamID, head.ID).Find(&rows).Error; err != nil {
		return application.Release{}, err
	}
	byID := map[uuid.UUID]releaseComponentRow{}
	for _, row := range rows {
		byID[row.ComponentID] = row
	}
	v := application.Release{ID: head.ID, TeamID: teamID, ApplicationID: appID, ApplicationVersion: head.ApplicationVersion, Revision: head.Revision, Baseline: head.Baseline, CreatedBy: head.CreatedBy, CreatedAt: head.CreatedAt, ContentHash: head.ContentHash}
	for _, c := range a.Components {
		row, ok := byID[c.ID]
		if !ok {
			return application.Release{}, application.ErrConflict
		}
		v.Components = append(v.Components, application.ReleaseComponent{Component: c, Image: row.Image, OriginID: row.OriginID, VerificationID: row.VerificationID})
	}
	hash, err := v.Hash()
	if err != nil || hash != head.ContentHash {
		return application.Release{}, application.ErrConflict
	}
	return v, nil
}

// Lock the application head before comparing the baseline, including an empty first release.
func (r *Repository) CreateRelease(ctx context.Context, opID, teamID, appID, actor uuid.UUID, version, baseline int, changes []application.Selection, now time.Time) error {
	db := r.db.WithContext(ctx)
	var head appRow
	if err := db.Clauses(clause.Locking{Strength: "UPDATE"}).Where("team_id=? AND id=?", teamID, appID).Take(&head).Error; err != nil {
		return err
	}
	if head.Archived || head.Version != version {
		return application.ErrConflict
	}
	var latest releaseRow
	res := db.Clauses(clause.Locking{Strength: "UPDATE"}).Where("team_id=? AND application_id=?", teamID, appID).Order("revision DESC").Limit(1).Find(&latest)
	if res.Error != nil {
		return res.Error
	}
	if latest.Revision != baseline {
		return application.ErrConflict
	}
	a, err := r.FindApplication(ctx, teamID, appID, version)
	if err != nil {
		return err
	}
	var previous *application.Release
	if baseline > 0 {
		prior, err := r.FindRelease(ctx, teamID, appID, baseline)
		if err != nil {
			return err
		}
		previous = &prior
	}
	resolve := func(team, project, origin uuid.UUID) (verification.Record, error) {
		var v verification.Record
		err := db.Clauses(clause.Locking{Strength: "UPDATE"}).Where("team_id=? AND project_id=? AND origin_id=?", team, project, origin).Order("created_at DESC,id DESC").Take(&v).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return v, application.ErrUnverified
		}
		if err != nil {
			return v, err
		}
		if v.Blocker(r.VerificationPolicies[project.String()], now) != "" || !r.VerificationAllowed(ctx, v, now) {
			return v, application.ErrUnverified
		}
		return v, nil
	}
	snapshot, err := a.Freeze(previous, baseline, changes, actor, now, resolve)
	if err != nil {
		return err
	}
	if previous != nil && previous.ContentHash == snapshot.ContentHash {
		return application.ErrConflict
	}
	row := releaseRow{ID: opID, TeamID: teamID, ApplicationID: appID, ApplicationVersion: version, Revision: baseline + 1, Baseline: baseline, ContentHash: snapshot.ContentHash, CreatedBy: actor, CreatedAt: now}
	if err = db.Create(&row).Error; err != nil {
		if catalogueDuplicate(err, "uk_revision", "releases.team_id") {
			return application.ErrConflict
		}
		return err
	}
	items := make([]releaseComponentRow, 0, len(snapshot.Components))
	for _, c := range snapshot.Components {
		items = append(items, releaseComponentRow{TeamID: teamID, ApplicationID: appID, ApplicationVersion: version, ReleaseID: opID, ComponentID: c.ID, OriginID: c.OriginID, VerificationID: c.VerificationID, Image: c.Image})
	}
	return db.CreateInBatches(&items, 100).Error
}
