package projectci

import (
	"github.com/google/uuid"
	"rock/internal/controlplane/project"
)

// SourceSnapshot identifies an imported tree, never a moving branch or a file path.
type SourceSnapshot struct {
	ID, TeamID, ProjectID uuid.UUID
	Kind                  project.SourceKind
	TreeDigest            string
	Commit                string
	UploadID              uuid.UUID
	ArchiveDigest         string
}

func (s SourceSnapshot) valid() bool {
	if s.ID == uuid.Nil || !artifactDigest.MatchString(s.TreeDigest) {
		return false
	}
	switch s.Kind {
	case project.SourceGit:
		return ValidCommit(s.Commit) && s.UploadID == uuid.Nil && s.ArchiveDigest == ""
	case project.SourceArchive:
		return s.Commit == "" && s.UploadID != uuid.Nil && artifactDigest.MatchString(s.ArchiveDigest)
	default:
		return false
	}
}

type PlanRevision struct {
	TeamID, ProjectID, PlanID uuid.UUID
	Version                   int
}

type BuildInput struct {
	Snapshot SourceSnapshot
	Plan     PlanRevision
}

// BindBuildInputs pairs server-resolved records. A failed batch produces no runnable subset.
// Authorization and target checks belong to preflight and must be repeated at submission.
func BindBuildInputs(p project.Project, source SourceSnapshot, plans []PlanRevision) ([]BuildInput, error) {
	if p.Validate() != nil || source.TeamID != p.TeamID || source.ProjectID != p.ID ||
		source.Kind != p.SourceKind() || !source.valid() || len(plans) == 0 {
		return nil, ErrInvalid
	}
	seen := make(map[uuid.UUID]bool, len(plans))
	inputs := make([]BuildInput, 0, len(plans))
	for _, plan := range plans {
		if plan.TeamID != p.TeamID || plan.ProjectID != p.ID || plan.PlanID == uuid.Nil ||
			plan.Version <= 0 || seen[plan.PlanID] {
			return nil, ErrInvalid
		}
		seen[plan.PlanID] = true
		inputs = append(inputs, BuildInput{Snapshot: source, Plan: plan})
	}
	return inputs, nil
}
