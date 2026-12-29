package projectci

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

const DockerfileTemplate = "builtin/dockerfile"

type DockerfileRequest struct {
	Context string `json:"context"`
	Tree    string `json:"tree_digest"`
	Grant   string `json:"grant_id"`
	Image   string `json:"image"`
}

func (d DockerfileRequest) Valid() bool {
	return artifactDigest.MatchString(d.Tree) && validDestination(d.Grant, d.Context, d.Image)
}

func validDestination(grant, dir, image string) bool {
	id, err := uuid.Parse(grant)
	return err == nil && id.String() == grant && id != uuid.Nil && fs.ValidPath(dir) && len(dir) <= 512 && !strings.Contains(dir, "\\") && strings.IndexFunc(dir, unicode.IsControl) < 0 && len(image) <= 100 && namespaceComponent.MatchString(image)
}

var ErrPlanChanged = errors.New("build plan unavailable or changed")

type PlanFields struct {
	PipelineTemplate string `json:"pipeline_template,omitempty"`
	Name             string `json:"name"`
	Context          string `json:"context"`
	Image            string `json:"image"`
	Grant            string `json:"grant_id" gorm:"column:grant_id"`
	Enabled          bool   `json:"enabled"`
}

func (f PlanFields) Valid() bool {
	if f.PipelineTemplate != "" && f.PipelineTemplate != ContainerPipeline {
		return false
	}
	return f.Name != "" && strings.TrimSpace(f.Name) == f.Name && strings.IndexFunc(f.Name, unicode.IsControl) < 0 && utf8.RuneCountInString(f.Name) <= 64 && validDestination(f.Grant, f.Context, f.Image)
}

type PlanSelection struct {
	SnapshotID string    `json:"snapshot_id,omitempty"`
	ID         uuid.UUID `json:"id"`
	Version    int       `json:"version"`
	Tree       string    `json:"tree_digest"`
}

type DockerfileBuild struct {
	DockerfileRequest
	PipelineTemplate string `json:"pipeline_template,omitempty"`
	PipelineDigest   string `json:"pipeline_digest,omitempty"`
	BatchID          string `json:"batch_id,omitempty"`
	ContextBucket    string `json:"context_bucket,omitempty"`
	SnapshotID       string `json:"snapshot_id,omitempty"`
	PlanID           string `json:"plan_id,omitempty"`
	PlanName         string `json:"plan_name,omitempty"`
	PlanVersion      int    `json:"plan_version,omitempty"`
	Target           string `json:"target"`
	GrantVersion     int    `json:"grant_version"`
	Builder          string `json:"builder"`
	Publisher        string `json:"publisher"`
}

func (d DockerfileBuild) MaxCompressedBytes() int {
	if d.ContextBucket != "" {
		return maxTransferBytes
	}
	return 8 * chunkSize
}

// Only explicitly trusted projects may use this pilot executor.
func BuildEnabled(id uuid.UUID) bool {
	if id == uuid.Nil || os.Getenv("ROCK_CI_PROJECT") != id.String() || !resourceName.MatchString(os.Getenv("ROCK_POD_NAMESPACE")) {
		return false
	}
	for _, k := range []string{"ROCK_CI_BUILDER", "ROCK_CI_PUBLISHER"} {
		name, digest, ok := strings.Cut(os.Getenv(k), "@")
		if !ok || name == "" || !artifactDigest.MatchString(digest) {
			return false
		}
	}
	return true
}
