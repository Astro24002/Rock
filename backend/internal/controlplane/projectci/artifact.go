package projectci

import (
	"regexp"
	"strings"

	"github.com/distribution/reference"
)

const (
	ArtifactNone      = "none"
	ArtifactCandidate = "candidate"
	ArtifactInvalid   = "invalid"
)

var artifactDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// A successful Workflow may be checks-only. Its outputs are claims, not proof
// that an image exists; never persist unvalidated parameter values.
func (r *Result) readArtifactOutputs(params []argoParameter, cfg Config) {
	r.ArtifactStatus = ArtifactNone
	if r.Status != "succeeded" {
		return
	}
	var ref, digest string
	var refs, digests int
	for _, p := range params {
		switch p.Name {
		case "artifact_reference":
			refs++
			ref = p.Value
		case "artifact_digest":
			digests++
			digest = p.Value
		}
	}
	if refs+digests == 0 {
		return
	}
	r.ArtifactStatus = ArtifactInvalid
	if refs > 1 || digests > 1 {
		r.ArtifactErrorCode = "DUPLICATE_OUTPUT"
		return
	}
	if reason := validateArtifact(ref, digest, cfg); reason != "" {
		r.ArtifactErrorCode = reason
		return
	}
	r.ArtifactStatus = ArtifactCandidate
	r.ArtifactReference, r.ArtifactDigest = ref, digest
}

func validateArtifact(ref, digest string, cfg Config) string {
	if ref == "" || digest == "" {
		return "MISSING_OUTPUT"
	}
	if !artifactDigest.MatchString(digest) {
		return "INVALID_DIGEST"
	}
	if len(ref) > 2048 {
		return "INVALID_REFERENCE"
	}
	// Parse the explicit registry as supplied; do not infer a default registry.
	parsed, err := reference.Parse(ref)
	named, ok := parsed.(reference.Named)
	if err != nil || !ok || reference.Domain(named) == "" {
		return "INVALID_REFERENCE"
	}
	if pinned, ok := parsed.(reference.Digested); ok && pinned.Digest().String() != digest {
		return "DIGEST_MISMATCH"
	}
	host, namespace := cfg.Environment["registry"], cfg.Environment["registry-namespace"]
	if cfg.RegistryKey == "" || cfg.RegistryVersion < 1 || host == "" || namespace == "" {
		return "MISSING_REGISTRY_SNAPSHOT"
	}
	if reference.Domain(named) != host || !strings.HasPrefix(reference.Path(named), namespace+"/") {
		return "REGISTRY_MISMATCH"
	}
	return ""
}

// CandidateRepository rechecks the immutable CI snapshot at the storage boundary.
func (run Run) CandidateRepository(result *Result) string {
	if result.Status != "succeeded" || result.ArtifactStatus != ArtifactCandidate {
		return ""
	}
	cfg := run.Configuration
	reason := validateArtifact(result.ArtifactReference, result.ArtifactDigest, cfg)
	validTemplate := ValidCIReference(cfg.Template)
	if cfg.Dockerfile != nil {
		d := cfg.Dockerfile
		validTemplate = cfg.Template == DockerfileTemplate && d.PipelineTemplate == ""
		if d.PipelineTemplate == ContainerPipeline {
			validTemplate = cfg.Template == ContainerPipeline && artifactDigest.MatchString(d.PipelineDigest)
		}
		validTemplate = validTemplate && result.ArtifactReference == d.Target
	}
	if cfg.TeamID != run.TeamID || cfg.ProjectID != run.ProjectID || cfg.DefinitionVersion <= 0 || !validTemplate || !ValidCommit(run.Commit) {
		reason = "INVALID_RUN_SNAPSHOT"
	}
	if reason != "" {
		result.ArtifactStatus, result.ArtifactErrorCode = ArtifactInvalid, reason
		result.ArtifactReference, result.ArtifactDigest = "", ""
		return ""
	}
	parsed, _ := reference.Parse(result.ArtifactReference)
	return reference.Path(parsed.(reference.Named))
}
