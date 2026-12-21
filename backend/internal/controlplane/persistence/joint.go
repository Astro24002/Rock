package persistence

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/verification"
)

type JointStatus struct {
	PolicyVersion int                  `json:"policy_version"`
	Blockers      []string             `json:"blockers"`
	Latest        *verification.Record `json:"latest,omitempty"`
	Valid         bool                 `json:"valid"`
}

func jointSubject(d delivery.Deployment, p delivery.Plan) string {
	type service struct {
		Name  string `json:"name"`
		Port  int    `json:"port"`
		Image string `json:"image"`
	}
	services := make([]service, 0, len(p.Components))
	for _, c := range p.Components {
		services = append(services, service{c.Name, c.Port, c.Image})
	}
	data, _ := json.Marshal(map[string]any{"deployment_id": d.ID, "plan_hash": d.PlanHash, "binding_id": d.BindingID, "release_id": d.ReleaseID, "cluster_uid": p.Binding.ClusterUID, "namespace": p.Binding.Namespace, "namespace_uid": p.Binding.NamespaceUID, "services": services})
	return string(data)
}

func (r *Repository) DeploymentVerification(ctx context.Context, tid, id uuid.UUID, now time.Time) (JointStatus, error) {
	var d delivery.Deployment
	if err := r.db.WithContext(ctx).Where("team_id=? AND id=?", tid, id).Take(&d).Error; err != nil {
		return JointStatus{}, err
	}
	p, err := d.FrozenPlan()
	if err != nil {
		return JointStatus{}, err
	}
	return r.jointStatus(ctx, d, p, now)
}

func (r *Repository) jointStatus(ctx context.Context, d delivery.Deployment, p delivery.Plan, now time.Time) (JointStatus, error) {
	blockers, err := r.testSource(ctx, d, p, now)
	if err != nil {
		return JointStatus{}, err
	}
	status := JointStatus{Blockers: append([]string{}, blockers...)}
	policy := r.VerificationPolicies[verification.BindingKey(d.BindingID)]
	if policy.TeamID == d.TeamID {
		status.PolicyVersion = policy.Version
	}
	var latest verification.Record
	err = r.db.WithContext(ctx).Where("team_id=? AND deployment_id=?", d.TeamID, d.ID).Order("created_at DESC,id DESC").Take(&latest).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return status, nil
	}
	if err != nil {
		return JointStatus{}, err
	}
	status.Latest = &latest
	status.Valid = len(blockers) == 0 && latest.JointBlocker(policy, now) == "" && r.jointAllowed(ctx, d, p, latest, now)
	return status, nil
}

// A healthy resample after a gap, rollout or drift must not revive old evidence.
func (r *Repository) jointAllowed(ctx context.Context, d delivery.Deployment, p delivery.Plan, v verification.Record, now time.Time) bool {
	policy := r.VerificationPolicies[verification.BindingKey(d.BindingID)]
	if policy.TeamID != d.TeamID || policy.BindingID == nil || *policy.BindingID != d.BindingID || policy.Version != v.PolicyVersion || policy.Hash() != v.PolicyHash || policy.Verifier != v.Verifier || policy.ValidHours != v.ValidHours || v.TeamID != d.TeamID.String() || v.DeploymentID != d.ID.String() || v.PlanHash != d.PlanHash || v.Subject != jointSubject(d, p) || v.Image != "" || v.OriginID != "" || v.ProjectID != "" {
		return false
	}
	actor, err := uuid.Parse(v.RequestedBy)
	if err != nil {
		return false
	}
	mid, err := uuid.Parse(v.MembershipID)
	if err != nil || r.deploymentAccess(ctx, p, actor, mid, now) != nil {
		return false
	}
	server, err := r.FindSystemArgoConfig(ctx)
	if err != nil || server == nil || !server.Enabled || server.Version != v.PlatformVersion || server.Namespace != v.Namespace {
		return false
	}
	var n int64
	return r.db.WithContext(ctx).Model(&delivery.RuntimeEvent{}).Where("team_id=? AND binding_id=? AND generation=? AND sampled_at>?", d.TeamID, d.BindingID, d.Generation, v.CreatedAt).Count(&n).Error == nil && n == 0
}

func (r *Repository) allowsDeploymentVerification(ctx context.Context, v verification.Record, now time.Time) bool {
	var d delivery.Deployment
	if r.db.WithContext(ctx).Where("team_id=? AND id=?", v.TeamID, v.DeploymentID).Take(&d).Error != nil {
		return false
	}
	p, err := d.FrozenPlan()
	if err != nil || !r.jointAllowed(ctx, d, p, v, now) {
		return false
	}
	blockers, err := r.testSource(ctx, d, p, now)
	return err == nil && len(blockers) == 0
}

func (r *Repository) QueueDeploymentVerification(ctx context.Context, id, tid, deployment, actor, membership uuid.UUID, version int, now time.Time) error {
	db := r.db.WithContext(ctx)
	var d delivery.Deployment
	lock := clause.Locking{Strength: "UPDATE"}
	if err := db.Clauses(lock).Where("team_id=? AND id=?", tid, deployment).Take(&d).Error; err != nil {
		return err
	}
	p, err := d.FrozenPlan()
	if err != nil {
		return err
	}
	if err = r.deploymentAccess(ctx, p, actor, membership, now); err != nil {
		return err
	}
	policy := r.VerificationPolicies[verification.BindingKey(d.BindingID)]
	if policy.TeamID != tid || policy.Version != version || version < 1 {
		return delivery.ErrConflict
	}
	var last verification.Record
	err = db.Clauses(lock).Where("team_id=? AND deployment_id=?", tid, deployment).Order("created_at DESC,id DESC").Take(&last).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if err == nil && (last.Status == "pending" || last.Status == "running" || !now.Truncate(time.Microsecond).After(last.CreatedAt)) {
		return delivery.ErrConflict
	}
	server, err := r.FindSystemArgoConfig(ctx)
	if err != nil {
		return err
	}
	if server == nil || !server.Enabled {
		return projectci.ErrNotConfigured
	}
	v := verification.Record{ID: id.String(), TeamID: tid.String(), DeploymentID: deployment.String(), PlanHash: d.PlanHash, Subject: jointSubject(d, p), RequestedBy: actor.String(), MembershipID: membership.String(), PolicyVersion: version, PolicyHash: policy.Hash(), Verifier: policy.Verifier, ValidHours: policy.ValidHours, PlatformVersion: server.Version, Namespace: server.Namespace, WorkflowName: "rock-joint-" + strings.ReplaceAll(id.String(), "-", ""), Status: "pending", CreatedAt: now, NextCheck: now}
	if len(v.Subject) > 60000 || !r.VerificationAllowed(ctx, v, now) {
		return delivery.ErrConflict
	}
	return db.Create(&v).Error
}
