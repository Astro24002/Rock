package projectci

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestWorkflowArtifactContract(t *testing.T) {
	const host = "registry.example.com:32443"
	const repo = host + "/adcp/team/backend"
	digest := "sha256:" + strings.Repeat("a", 64)
	pair := func(ref, hash string) []argoParameter {
		return []argoParameter{{"artifact_reference", ref}, {"artifact_digest", hash}}
	}
	valid := pair(repo+":build-42", digest)
	run := Run{ID: uuid.New(), TeamID: uuid.New(), ProjectID: uuid.New(), WorkflowName: "test", Commit: strings.Repeat("b", 40), Branch: "main", RepositoryURL: "https://git.example/backend.git"}
	run.Configuration = Config{Namespace: "rock", RegistryKey: "default", RegistryVersion: 3, Environment: map[string]string{"registry": host, "registry-namespace": "adcp"}}
	args, err := json.Marshal(map[string][]argoParameter{"parameters": {
		{"repository", run.RepositoryURL}, {"branch", run.Branch}, {"commit", run.Commit}, {"run_id", run.ID.String()},
	}})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, phase            string
		outputs                []argoParameter
		classification, reason string
	}{
		{"checks only", "Succeeded", nil, "none", ""},
		{"unrelated", "Succeeded", []argoParameter{{"other", "ignored"}}, "none", ""},
		{"port and tag", "Succeeded", valid, "candidate", ""},
		{"without tag", "Succeeded", pair(repo, digest), "candidate", ""},
		{"pinned", "Succeeded", pair(repo+"@"+digest, digest), "candidate", ""},
		{"tag and digest", "Succeeded", pair(repo+":v1@"+digest, digest), "candidate", ""},
		{"mismatch", "Succeeded", pair(repo+"@sha256:"+strings.Repeat("c", 64), digest), "invalid", "DIGEST_MISMATCH"},
		{"reference only", "Succeeded", valid[:1], "invalid", "MISSING_OUTPUT"},
		{"digest only", "Succeeded", valid[1:], "invalid", "MISSING_OUTPUT"},
		{"empty pair", "Succeeded", pair("", ""), "invalid", "MISSING_OUTPUT"},
		{"duplicate reference", "Succeeded", append(valid, valid[0]), "invalid", "DUPLICATE_OUTPUT"},
		{"duplicate digest", "Succeeded", append(valid, argoParameter{"artifact_digest", "bad"}), "invalid", "DUPLICATE_OUTPUT"},
		{"upper case", "Succeeded", pair(repo, "sha256:"+strings.Repeat("A", 64)), "invalid", "INVALID_DIGEST"},
		{"short digest", "Succeeded", pair(repo, digest[:70]), "invalid", "INVALID_DIGEST"},
		{"url credentials", "Succeeded", pair("https://user:private-value@"+repo, digest), "invalid", "INVALID_REFERENCE"},
		{"control character", "Succeeded", pair(repo+"\nprivate-value", digest), "invalid", "INVALID_REFERENCE"},
		{"path traversal", "Succeeded", pair(repo+"/../app", digest), "invalid", "INVALID_REFERENCE"},
		{"unnamed registry", "Succeeded", pair("backend", digest), "invalid", "INVALID_REFERENCE"},
		{"wrong port", "Succeeded", pair("registry.example.com/adcp/backend", digest), "invalid", "REGISTRY_MISMATCH"},
		{"namespace prefix", "Succeeded", pair(host+"/adcp-other/backend", digest), "invalid", "REGISTRY_MISMATCH"},
		{"legacy snapshot", "Succeeded", valid, "invalid", "MISSING_REGISTRY_SNAPSHOT"},
		{"not complete", "Running", valid, "none", ""},
		{"failed", "Failed", valid, "none", ""},
		{"canceled", "Failed", valid, "none", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := run
			wf := argoWorkflow{Metadata: argoMetadata{Name: input.WorkflowName, Namespace: "rock", Labels: map[string]string{
				"rock.dev/run-id": input.ID.String(), "rock.dev/team-id": input.TeamID.String(), "rock.dev/project-id": input.ProjectID.String(),
			}}, Spec: map[string]json.RawMessage{"arguments": args}}
			if tc.name == "canceled" {
				input.CancelRequested = true
				wf.Spec["shutdown"] = json.RawMessage(`"Terminate"`)
			}
			if tc.name == "legacy snapshot" {
				input.Configuration.RegistryVersion = 0
			}
			wf.Status.Phase = tc.phase
			wf.Status.Outputs.Parameters = tc.outputs
			data, err := json.Marshal(wf)
			require.NoError(t, err)
			result, err := decodeWorkflow(data, input)
			require.NoError(t, err)
			if input.CancelRequested {
				require.Equal(t, "canceled", result.Status)
			} else {
				require.Equal(t, phase(tc.phase), result.Status)
			}
			require.Equal(t, tc.classification, result.ArtifactStatus)
			require.Equal(t, tc.reason, result.ArtifactErrorCode)
			if tc.classification == "candidate" {
				require.Equal(t, tc.outputs[0].Value, result.ArtifactReference)
				require.Equal(t, digest, result.ArtifactDigest)
			} else {
				require.Empty(t, result.ArtifactReference)
				require.Empty(t, result.ArtifactDigest)
			}
			encoded, err := json.Marshal(result)
			require.NoError(t, err)
			require.NotContains(t, string(encoded), "private-value")
		})
	}
}

func TestLegacyArtifactResult(t *testing.T) {
	var result Result
	require.NoError(t, json.Unmarshal([]byte(`{"status":"succeeded","steps":[],"artifact_reference":"registry.example/app:v1","artifact_digest":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`), &result))
	require.Equal(t, "registry.example/app:v1", result.ArtifactReference)
	require.Empty(t, result.ArtifactStatus, "historical data must not silently become a candidate")
}
