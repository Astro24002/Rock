package persistence

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/repobrowse"
)

func (r *Repository) ProjectActivity(ctx context.Context, teamID uuid.UUID, projects []project.Project) (map[string]*project.Activity, error) {
	activity := make(map[string]*project.Activity, len(projects))
	keys := make(map[string]string, len(projects))
	for _, p := range projects {
		activity[p.ID.String()] = &project.Activity{}
		keys[p.ID.String()] = repobrowse.ConfigKey(p)
	}
	if len(projects) == 0 {
		return activity, nil
	}
	db := r.db.WithContext(ctx)
	var caches []struct {
		ProjectID, ConfigKey, RemoteHead string
		Branches                         []byte
	}
	branchesExpr, deploymentExpr := "JSON_EXTRACT(data, '$.overview.branches')", "JSON_EXTRACT(result,'$.deployment')"
	headExpr := "JSON_EXTRACT(data, '$.overview.default_branch')"
	if db.Dialector.Name() == "mysql" {
		headExpr = "JSON_UNQUOTE(" + headExpr + ")"
	}
	if db.Dialector.Name() == "postgres" {
		headExpr = "convert_from(data, 'UTF8')::json->'overview'->>'default_branch'"
		branchesExpr = "convert_from(data, 'UTF8')::json->'overview'->'branches'"
		deploymentExpr = "convert_from(result, 'UTF8')::json->'deployment'"
	}
	err := db.Table("repository_caches").Select("project_id, config_key, "+branchesExpr+" AS branches, "+headExpr+" AS remote_head").Where("team_id = ?", teamID.String()).Scan(&caches).Error
	if err != nil {
		return nil, err
	}
	for _, cache := range caches {
		item := activity[cache.ProjectID]
		if item == nil || keys[cache.ProjectID] != cache.ConfigKey || len(cache.Branches) == 0 {
			continue
		}
		var branches []repobrowse.Branch
		if err := json.Unmarshal(cache.Branches, &branches); err != nil {
			return nil, err
		}
		for _, branch := range branches {
			if branch.Name == cache.RemoteHead {
				item.RepositoryDefault = branch.Name
			}
			if !branch.UpdatedAt.IsZero() && (item.Code == nil || branch.UpdatedAt.After(item.Code.At)) {
				item.Code = &project.ActivityEntry{Value: branch.Name, At: branch.UpdatedAt}
			}
		}
	}
	var runs []struct {
		ProjectID, Branch, Status string
		CreatedAt                 time.Time
	}
	err = db.Raw(`SELECT r.project_id,r.branch,r.status,r.created_at FROM projects p JOIN project_ci_runs r ON r.id=(
		SELECT id FROM project_ci_runs WHERE team_id=p.team_id AND project_id=p.id ORDER BY created_at DESC,id DESC LIMIT 1)
		WHERE p.team_id=?`, teamID.String()).Scan(&runs).Error
	if err != nil {
		return nil, err
	}
	for _, run := range runs {
		if item := activity[run.ProjectID]; item != nil {
			item.Integration = &project.ActivityEntry{Value: run.Branch, At: run.CreatedAt.UTC(), Status: run.Status}
		}
	}
	var deployments []struct {
		ProjectID  string
		Deployment []byte
	}
	err = db.Table("project_ci_runs").Select("project_id, "+deploymentExpr+" AS deployment").
		Where("team_id=? AND status='succeeded' AND "+deploymentExpr+" IS NOT NULL", teamID.String()).Scan(&deployments).Error
	if err != nil {
		return nil, err
	}
	for _, row := range deployments {
		var entry project.ActivityEntry
		if err := json.Unmarshal(row.Deployment, &entry); err != nil {
			return nil, err
		}
		if item := activity[row.ProjectID]; item != nil && (item.Deployment == nil || entry.At.After(item.Deployment.At)) {
			item.Deployment = &entry
		}
	}
	return activity, nil
}
