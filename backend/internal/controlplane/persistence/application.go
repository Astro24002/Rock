package persistence

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/application"
)

type appRow struct {
	ID        uuid.UUID `gorm:"primaryKey" json:"id"`
	TeamID    uuid.UUID `gorm:"uniqueIndex:uk_app_slug" json:"team_id"`
	Slug      string    `gorm:"uniqueIndex:uk_app_slug" json:"slug"`
	Name      string    `json:"name"`
	Version   int       `json:"version"`
	Archived  bool      `json:"archived"`
	CreatedAt time.Time `json:"created_at"`
}

func (appRow) TableName() string { return "applications" }

type AppVersionKey struct {
	TeamID        uuid.UUID `gorm:"primaryKey"`
	ApplicationID uuid.UUID `gorm:"primaryKey"`
	Version       int       `gorm:"primaryKey;autoIncrement:false"`
}
type appVersionRow struct {
	AppVersionKey
	Name        string
	Archived    bool
	OperationID uuid.UUID
}

func (appVersionRow) TableName() string { return "application_versions" }

type componentRow struct {
	AppVersionKey
	ID              uuid.UUID `gorm:"primaryKey"`
	ComponentKey    string
	ProjectID       uuid.UUID
	TemplateVersion int
	Port            int
}

func (componentRow) TableName() string { return "components" }

type dependencyRow struct {
	AppVersionKey
	ComponentID uuid.UUID `gorm:"primaryKey"`
	DependsOn   uuid.UUID `gorm:"primaryKey"`
}

func (dependencyRow) TableName() string { return "component_dependencies" }

func (r *Repository) ListApplications(ctx context.Context, teamID, cursor, projectID uuid.UUID) (application.Page, error) {
	page := application.Page{Items: []application.Application{}}
	db := r.db.WithContext(ctx).Model(&appRow{}).Where("team_id=?", teamID)
	if projectID != uuid.Nil {
		db = db.Where("EXISTS (SELECT 1 FROM components c WHERE c.team_id=applications.team_id AND c.application_id=applications.id AND c.version=applications.version AND c.project_id=?)", projectID)
	}
	if cursor != uuid.Nil {
		var anchor appRow
		if err := db.Session(&gorm.Session{}).Where("id=?", cursor).Take(&anchor).Error; err != nil {
			return page, err
		}
		db = db.Where("created_at < ? OR (created_at=? AND id<?)", anchor.CreatedAt, anchor.CreatedAt, anchor.ID)
	}
	var rows []appRow
	if err := db.Order("created_at DESC,id DESC").Limit(21).Find(&rows).Error; err != nil {
		return page, err
	}
	if len(rows) > 20 {
		rows = rows[:20]
		page.Next = rows[19].ID.String()
	}
	for _, row := range rows {
		page.Items = append(page.Items, application.Application{ID: row.ID, TeamID: teamID, Slug: row.Slug, Name: row.Name, Archived: row.Archived, Version: row.Version, CreatedAt: row.CreatedAt})
	}
	return page, nil
}

func (r *Repository) FindApplication(ctx context.Context, teamID, id uuid.UUID, version int) (application.Application, error) {
	var a application.Application
	var head appRow
	db := r.db.WithContext(ctx)
	if err := db.Where("team_id=? AND id=?", teamID, id).Take(&head).Error; err != nil {
		return a, err
	}
	if version == 0 {
		version = head.Version
	}
	key := AppVersionKey{teamID, id, version}
	var snapshot appVersionRow
	if err := db.Where(&key).Take(&snapshot).Error; err != nil {
		return a, err
	}
	var definitions []componentRow
	var edges []dependencyRow
	if err := db.Where(&key).Find(&definitions).Error; err != nil {
		return a, err
	}
	if err := db.Where(&key).Find(&edges).Error; err != nil {
		return a, err
	}
	deps := map[uuid.UUID][]uuid.UUID{}
	for _, edge := range edges {
		deps[edge.ComponentID] = append(deps[edge.ComponentID], edge.DependsOn)
	}
	a = application.Application{ID: id, TeamID: teamID, Slug: head.Slug, Name: snapshot.Name, Version: version, Archived: snapshot.Archived, CreatedAt: head.CreatedAt}
	for _, c := range definitions {
		a.Components = append(a.Components, application.Component{ID: c.ID, Key: c.ComponentKey, ProjectID: c.ProjectID, Template: application.Template{Version: c.TemplateVersion, Port: c.Port}, DependsOn: deps[c.ID]})
	}
	ordered, err := a.Ordered()
	a.Components = ordered
	return a, err
}

// SaveApplication runs inside the command transaction. All definition rows are append-only.
func (r *Repository) SaveApplication(ctx context.Context, opID uuid.UUID, a application.Application) error {
	db := r.db.WithContext(ctx)
	if a.Version > 1 {
		var current appRow
		if err := db.Clauses(clause.Locking{Strength: "UPDATE"}).Where("team_id=? AND id=?", a.TeamID, a.ID).Take(&current).Error; err != nil {
			return err
		}
		if current.Archived || current.Version != a.Version-1 {
			return application.ErrConflict
		}
		previous, err := r.FindApplication(ctx, a.TeamID, a.ID, current.Version)
		if err != nil {
			return err
		}
		a.Slug = current.Slug
		if a.Archived {
			a.Name = previous.Name
			a.Components = previous.Components
		}
		old := map[uuid.UUID]application.Component{}
		for _, c := range previous.Components {
			old[c.ID] = c
		}
		for _, c := range a.Components {
			if was, ok := old[c.ID]; ok && (c.Template.Version < was.Template.Version || c.Template.Version == was.Template.Version && c.Template.Port != was.Template.Port) {
				return application.ErrConflict
			}
		}
	}
	ordered, err := a.Ordered()
	if err != nil {
		return err
	}
	projects := map[uuid.UUID]bool{}
	for _, c := range ordered {
		projects[c.ProjectID] = true
	}
	ids := make([]uuid.UUID, 0, len(projects))
	for id := range projects {
		ids = append(ids, id)
	}
	if !a.Archived {
		var count int64
		if err = db.Model(&projectRow{}).Where("team_id=? AND id IN ? AND status='active'", a.TeamID, ids).Count(&count).Error; err != nil {
			return err
		}
		if count != int64(len(ids)) {
			return application.ErrSource
		}
	}
	if a.Version == 1 {
		if a.Archived || a.ID != opID {
			return application.ErrInvalid
		}
		err = db.Create(&appRow{ID: a.ID, TeamID: a.TeamID, Slug: a.Slug, Name: a.Name, Version: 1, CreatedAt: a.CreatedAt}).Error
		if errors.Is(err, gorm.ErrDuplicatedKey) || catalogueDuplicate(err, "uk_app_slug", "applications.team_id, applications.slug") {
			return application.ErrConflict
		}
		if err != nil {
			return err
		}
	} else {
		res := db.Model(&appRow{}).Where("team_id=? AND id=? AND version=? AND archived=?", a.TeamID, a.ID, a.Version-1, false).Updates(map[string]any{"name": a.Name, "version": a.Version, "archived": a.Archived})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return application.ErrConflict
		}
	}
	key := AppVersionKey{a.TeamID, a.ID, a.Version}
	if err = db.Create(&appVersionRow{key, a.Name, a.Archived, opID}).Error; err != nil {
		return err
	}
	var components []componentRow
	var edges []dependencyRow
	for _, c := range ordered {
		components = append(components, componentRow{key, c.ID, c.Key, c.ProjectID, c.Template.Version, c.Template.Port})
		for _, dep := range c.DependsOn {
			edges = append(edges, dependencyRow{key, c.ID, dep})
		}
	}
	if err = db.CreateInBatches(&components, 100).Error; err != nil {
		return err
	}
	if len(edges) > 0 {
		return db.CreateInBatches(&edges, 100).Error
	}
	return nil
}
