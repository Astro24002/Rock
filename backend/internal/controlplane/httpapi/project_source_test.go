package httpapi

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/project"
)

func TestProjectResponseLegacySource(t *testing.T) {
	p := project.Project{RepositoryURL: "https://git.example/org/app", DefaultBranch: "main"}
	data, err := json.Marshal(projectResponse(p))
	require.NoError(t, err)
	var fields map[string]any
	require.NoError(t, json.Unmarshal(data, &fields))
	require.Equal(t, "git", fields["source_kind"])
	require.Equal(t, p.RepositoryURL, fields["repository_url"])
	require.Equal(t, p.DefaultBranch, fields["default_branch"])
}
