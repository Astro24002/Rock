package workspace

import (
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

type Status string

const (
	StatusRequested    Status = "requested"
	StatusProvisioning Status = "provisioning"
	StatusPausing      Status = "pausing"
	StatusResuming     Status = "resuming"
	StatusRecycling    Status = "recycling"
	StatusReady        Status = "ready"
	StatusPaused       Status = "paused"
	StatusRecycled     Status = "recycled"
	StatusFailed       Status = "failed"
)

var (
	branchPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,254}$`)
	commitPattern = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
	imagePattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]*@sha256:[0-9a-f]{64}$`)
)

type Workspace struct {
	ID                     uuid.UUID
	TeamID                 uuid.UUID
	ProjectID              uuid.UUID
	OwnerUserID            uuid.UUID
	Name                   string
	Note                   string
	SourceBranch           string
	SourceCommit           string
	WorkBranch             string
	ImageReference         string
	EnvironmentVersionID   *uuid.UUID
	ModelBindingID         *uuid.UUID
	RepositoryCredentialID *uuid.UUID
	Status                 Status
	Runtime                Runtime
	Version                int
	CreatedAt              time.Time
	UpdatedAt              time.Time
}

func (w Workspace) Validate() error {
	if w.ModelBindingID != nil && (*w.ModelBindingID == uuid.Nil || w.EnvironmentVersionID == nil) {
		return errors.New("model binding requires an environment version")
	}
	if w.ID == uuid.Nil || w.TeamID == uuid.Nil || w.ProjectID == uuid.Nil || w.OwnerUserID == uuid.Nil ||
		w.Name == "" || w.SourceBranch == "" || w.SourceCommit == "" || w.WorkBranch == "" ||
		w.ImageReference == "" || (w.EnvironmentVersionID != nil && *w.EnvironmentVersionID == uuid.Nil) || (w.RepositoryCredentialID != nil && *w.RepositoryCredentialID == uuid.Nil) || !w.Status.Valid() || w.Version <= 0 {
		return errors.New("workspace identity is invalid")
	}
	if len(w.Name) > 63 || len(w.Note) > 500 || len(w.SourceBranch) > 255 || len(w.SourceCommit) > 64 ||
		len(w.WorkBranch) > 255 || len(w.ImageReference) > 2048 {
		return errors.New("workspace field exceeds its limit")
	}
	if strings.TrimSpace(w.Name) != w.Name || strings.TrimSpace(w.Note) != w.Note ||
		strings.TrimSpace(w.SourceBranch) != w.SourceBranch || strings.TrimSpace(w.WorkBranch) != w.WorkBranch ||
		strings.TrimSpace(w.ImageReference) != w.ImageReference {
		return errors.New("workspace fields are not normalized")
	}
	if !validWorkspaceBranch(w.SourceBranch) || !validWorkspaceBranch(w.WorkBranch) || w.SourceBranch == w.WorkBranch ||
		!commitPattern.MatchString(w.SourceCommit) || !imagePattern.MatchString(w.ImageReference) {
		return errors.New("workspace code or image reference is invalid")
	}
	if w.CreatedAt.IsZero() || w.UpdatedAt.IsZero() || w.CreatedAt.Location() != time.UTC || w.UpdatedAt.Location() != time.UTC {
		return errors.New("workspace timestamps must be UTC")
	}
	return nil
}

func validWorkspaceBranch(value string) bool {
	if !branchPattern.MatchString(value) || strings.Contains(value, "..") || strings.Contains(value, "//") ||
		strings.Contains(value, "@{") || strings.HasSuffix(value, ".") || strings.HasSuffix(value, "/") {
		return false
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == "" || segment == "." || strings.HasSuffix(segment, ".lock") {
			return false
		}
	}
	return true
}

func (s Status) Valid() bool {
	return s == StatusRequested || s == StatusProvisioning || s == StatusPausing || s == StatusResuming || s == StatusRecycling || s == StatusReady || s == StatusPaused || s == StatusRecycled || s == StatusFailed
}
