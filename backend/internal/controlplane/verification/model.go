package verification

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/distribution/reference"
	"github.com/google/uuid"
)

type Policy struct {
	TeamID     uuid.UUID  `json:"team_id"`
	ProjectID  uuid.UUID  `json:"project_id"`
	BindingID  *uuid.UUID `json:"binding_id,omitempty"`
	Version    int        `json:"version"`
	Verifier   string     `json:"verifier"`
	ValidHours int        `json:"valid_hours"`
}

type Policies map[string]Policy

func BindingKey(id uuid.UUID) string { return "binding:" + id.String() }

func LoadPolicies(path string) (Policies, error) {
	result := Policies{}
	if path == "" {
		return result, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var entries []Policy
	if json.Unmarshal(b, &entries) != nil {
		return nil, errors.New("invalid verification policy JSON")
	}
	for _, p := range entries {
		key := p.ProjectID.String()
		if p.BindingID != nil {
			if *p.BindingID == uuid.Nil || p.ProjectID != uuid.Nil {
				return nil, errors.New("invalid deployment verification policy")
			}
			key = BindingKey(*p.BindingID)
		}
		if p.TeamID == uuid.Nil || (p.BindingID == nil && p.ProjectID == uuid.Nil) || p.Version < 1 || p.ValidHours < 1 || p.ValidHours > 24*30 || result[key].Version != 0 || !Pinned(p.Verifier) {
			return nil, errors.New("invalid or duplicate project verification policy")
		}
		result[key] = p
	}
	return result, nil
}

func Pinned(s string) bool {
	n, err := reference.ParseNormalizedNamed(s)
	d, ok := n.(reference.Canonical)
	_, tag := n.(reference.Tagged)
	return err == nil && ok && !tag && d.String() == s && strings.HasPrefix(d.Digest().String(), "sha256:")
}

func (p Policy) Hash() string {
	b, _ := json.Marshal(p)
	return fmt.Sprintf("%x", sha256.Sum256(append([]byte("rock-verify-v1:"), b...)))
}

type Record struct {
	ID              string     `json:"id" gorm:"primaryKey"`
	TeamID          string     `json:"team_id"`
	ProjectID       string     `json:"project_id,omitempty" gorm:"default:null"`
	OriginID        string     `json:"origin_id,omitempty" gorm:"default:null"`
	DeploymentID    string     `json:"deployment_id,omitempty" gorm:"default:null"`
	PlanHash        string     `json:"plan_hash,omitempty" gorm:"default:null"`
	Subject         string     `json:"-" gorm:"default:null"`
	RequestedBy     string     `json:"requested_by"`
	MembershipID    string     `json:"-"`
	Image           string     `json:"image"`
	PolicyVersion   int        `json:"policy_version"`
	PolicyHash      string     `json:"policy_hash"`
	Verifier        string     `json:"verifier"`
	ValidHours      int        `json:"valid_hours"`
	PlatformVersion int        `json:"platform_version"`
	Namespace       string     `json:"namespace"`
	WorkflowName    string     `json:"workflow_name"`
	WorkflowUID     string     `json:"workflow_uid"`
	Status          string     `json:"status"`
	Step            string     `json:"step"`
	Reason          string     `json:"reason,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	FinishedAt      *time.Time `json:"finished_at,omitempty"`
	ExpiresAt       *time.Time `json:"expires_at,omitempty"`
	NextCheck       time.Time  `json:"-"`
	Lease           string     `json:"-"`
}

func (Record) TableName() string { return "verifications" }

func (v Record) Blocker(p Policy, now time.Time) string {
	if v.DeploymentID != "" || p.BindingID != nil {
		return "WRONG_SUBJECT"
	}
	return v.resultBlocker(p, now)
}

func (v Record) JointBlocker(p Policy, now time.Time) string {
	if v.DeploymentID == "" || p.BindingID == nil || v.ProjectID != "" || v.OriginID != "" || v.Image != "" {
		return "WRONG_SUBJECT"
	}
	return v.resultBlocker(p, now)
}

func (v Record) resultBlocker(p Policy, now time.Time) string {
	switch {
	case p.Version == 0 || p.TeamID.String() != v.TeamID || (p.BindingID == nil && p.ProjectID.String() != v.ProjectID) || p.Hash() != v.PolicyHash:
		return "POLICY_CHANGED"
	case v.Status != "passed" || v.Step != "Succeeded" || v.WorkflowUID == "" || v.FinishedAt == nil || v.ExpiresAt == nil:
		return "VERIFICATION_REQUIRED"
	case !now.Before(*v.ExpiresAt):
		return "VERIFICATION_EXPIRED"
	}
	return ""
}
