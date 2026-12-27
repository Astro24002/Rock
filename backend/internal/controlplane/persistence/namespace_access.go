package persistence

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/namespaceops"
	"rock/internal/controlplane/resources"
)

type NamespaceDiscovery interface {
	DiscoverNamespaces(context.Context, string) ([]resources.Namespace, error)
}

type NamespaceAccess struct {
	Name            string                `json:"name"`
	UID             string                `json:"uid,omitempty"`
	TeamID          string                `json:"team_id,omitempty"`
	TeamName        string                `json:"team_name,omitempty"`
	EnvironmentID   string                `json:"environment_id,omitempty"`
	EnvironmentName string                `json:"environment_name,omitempty"`
	Grants          []NamespaceTeamAccess `json:"grants" gorm:"-"`
	Source          string                `json:"source"`
	Status          string                `json:"status"`
}

type NamespaceTeamAccess struct {
	TeamID   string `json:"team_id"`
	TeamName string `json:"team_name"`
	Revision string `json:"revision,omitempty"`
}

type NamespaceInventory struct {
	Items     []NamespaceAccess `json:"items"`
	Discovery string            `json:"discovery"`
}

// Never treat failure to enumerate the cluster as evidence that grants are stale.
func (r *Repository) NamespaceInventory(ctx context.Context, actor uuid.UUID, api NamespaceDiscovery, name string) (NamespaceInventory, error) {
	out := NamespaceInventory{Discovery: "ok", Items: []NamespaceAccess{}}
	if _, err := r.FindEffectivePlatformAdmin(ctx, actor, time.Now().UTC()); err != nil {
		return out, err
	}
	if name != "" && !namespaceops.ValidName(name) {
		return out, ErrEnvironmentInput
	}
	var live []resources.Namespace
	var err error
	if api == nil {
		err = resources.ErrUnavailable
	} else {
		live, err = api.DiscoverNamespaces(ctx, name)
	}
	switch {
	case err == nil:
	case errors.Is(err, resources.ErrRBAC):
		out.Discovery = "forbidden"
	case errors.Is(err, resources.ErrLimit):
		out.Discovery = "limit"
	case name != "" && errors.Is(err, resources.ErrChanged):
	default:
		out.Discovery = "unavailable"
	}
	rows := map[string]NamespaceAccess{}
	if err == nil {
		for _, ns := range live {
			row := NamespaceAccess{Name: ns.Name, UID: ns.UID.String(), Source: "external", Status: "available", Grants: []NamespaceTeamAccess{}}
			if ns.Reserved {
				row.Source, row.Status = "reserved", "reserved"
			} else if ns.Protected {
				row.Status = "protected"
			}
			rows[ns.Name] = row
		}
	}
	// Select only identifiers and display names, never deployment credentials.
	var records []struct {
		NamespaceAccess `gorm:"embedded"`
		Revision        string
	}
	err = r.db.WithContext(ctx).Raw(`
 SELECT b.*, t.name AS team_name, e.name AS environment_name FROM (
   SELECT namespace AS name, uid, team_id, environment_id, revision, 'external' AS source, 'assigned' AS status
   FROM namespace_grants WHERE environment_id IS NULL
   UNION ALL
   SELECT l.name, l.uid, l.team_id, l.environment_id, NULL, 'environment',
     CASE WHEN l.status IN ('pending','reclaiming') THEN 'pending'
          WHEN l.status='active' AND g.revision IS NOT NULL THEN 'managed' ELSE 'protected' END
   FROM namespace_lifecycle l LEFT JOIN namespace_grants g
     ON g.namespace=l.name AND g.uid=l.uid AND g.environment_id=l.environment_id AND g.team_id=l.team_id
   WHERE l.active_marker=1
 ) b LEFT JOIN teams t ON t.id=b.team_id
 LEFT JOIN team_delivery_environments e ON e.id=b.environment_id AND e.team_id=b.team_id
 WHERE (?='' OR b.name=?) ORDER BY b.name,t.name,b.team_id`, name, name).Scan(&records).Error
	if err != nil {
		return out, err
	}
	for _, record := range records {
		row := record.NamespaceAccess
		ns, present := rows[row.Name]
		row.Grants = []NamespaceTeamAccess{}
		if row.Status == "assigned" || row.Status == "managed" {
			grant := NamespaceTeamAccess{TeamID: row.TeamID, TeamName: row.TeamName, Revision: record.Revision}
			if row.Source == "external" {
				row.TeamID, row.TeamName = "", ""
				if len(ns.Grants) > 0 {
					ns.Grants = append(ns.Grants, grant)
					rows[row.Name] = ns
					continue
				}
			}
			row.Grants = append(row.Grants, grant)
			if out.Discovery != "ok" {
				row.Status = "unknown"
			} else if !present || ns.UID != row.UID {
				row.Status = "stale"
			} else if row.Source == "external" && ns.Status != "available" {
				row.Status = "protected"
			}
		}
		rows[row.Name] = row
	}
	for _, v := range rows {
		out.Items = append(out.Items, v)
	}
	sort.Slice(out.Items, func(i, j int) bool { return out.Items[i].Name < out.Items[j].Name })
	return out, nil
}

// Serialize reservations across the live grant and lifecycle tables, even
// when neither table has a row for this name yet. No network calls under lock.
func lockNamespaceAllocation(tx *gorm.DB) error {
	return tx.Clauses(envLock).First(&namespacePolicyImport{}, 1).Error
}

func (r *Repository) GrantExternalNamespace(ctx context.Context, a EnvironmentActor, api NamespaceDiscovery, name string, uid, tid uuid.UUID) (EnvironmentResult, error) {
	if !namespaceops.ValidName(name) || uid == uuid.Nil || tid == uuid.Nil {
		return EnvironmentResult{}, ErrEnvironmentInput
	}
	if _, err := r.FindEffectivePlatformAdmin(ctx, a.ID, time.Now().UTC()); err != nil {
		return EnvironmentResult{}, err
	}
	if api == nil {
		return EnvironmentResult{}, namespaceops.ErrUnavailable
	}
	live, err := api.DiscoverNamespaces(ctx, name)
	if errors.Is(err, resources.ErrChanged) {
		return EnvironmentResult{}, ErrEnvironmentConflict
	}
	if err != nil {
		return EnvironmentResult{}, err
	}
	if len(live) != 1 || live[0].Name != name || live[0].UID != uid || live[0].Reserved || live[0].Protected {
		return EnvironmentResult{}, ErrEnvironmentConflict
	}
	cmd := newEnvironmentCommand(a, "namespace.grant", uuid.Nil, uid, []any{name, tid})
	cmd.Namespace = name
	cmd, _, err = r.environmentWrite(ctx, cmd, func(tx *gorm.DB, c *environmentCommand) error {
		if _, err := envTeam(tx, tid); err != nil {
			return err
		}
		if err := lockNamespaceAllocation(tx); err != nil {
			return err
		}
		for _, q := range []*gorm.DB{
			tx.Model(&namespaceLifecycle{}).Where("(name=? AND active_marker=1) OR uid=?", name, uid),
			tx.Model(&credential.DeploymentTarget{}).Where("namespace=?", name),
			// Sharing requires the same live object and a different team.
			tx.Model(&namespaceGrant{}).Where("(namespace=? OR uid=?) AND (namespace<>? OR uid<>? OR team_id=? OR environment_id IS NOT NULL)", name, uid, name, uid, tid),
		} {
			if err := rejectEnvironmentReferences(q); err != nil {
				return err
			}
		}
		c.TeamID = &tid
		return storeGrant(tx, &a.ID, nil, &resources.Grant{Team: tid, Namespace: name, UID: uid})
	})
	return cmd.EnvironmentResult, err
}

// Revocation does not require Kubernetes access or a still-active team.
func (r *Repository) RevokeExternalNamespace(ctx context.Context, a EnvironmentActor, name string, revision uuid.UUID) (EnvironmentResult, error) {
	if !namespaceops.ValidName(name) || revision == uuid.Nil {
		return EnvironmentResult{}, ErrEnvironmentInput
	}
	cmd := newEnvironmentCommand(a, "namespace.revoke", uuid.Nil, revision, name)
	cmd, _, err := r.environmentWrite(ctx, cmd, func(tx *gorm.DB, c *environmentCommand) error {
		var row namespaceGrant
		err := tx.Clauses(envLock).Where("namespace=? AND revision=? AND environment_id IS NULL", name, revision).Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrEnvironmentConflict
		}
		if err != nil {
			return err
		}
		c.TeamID, c.ObjectID, c.Namespace = &row.Team, row.UID, name
		return storeGrant(tx, &a.ID, (*resources.Grant)(&row), nil)
	})
	return cmd.EnvironmentResult, err
}
