package credential

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRegistryCredentialMatchesDockerNormalizedOrigin(t *testing.T) {
	for _, tc := range []struct {
		endpoint, image string
		matches         bool
	}{
		{"https://registry.example.com", "registry.example.com/team/ide", true},
		{"https://registry.example.com", "registry.example.com:443/team/ide", true},
		{"https://registry.example.com:5443", "registry.example.com:5443/team/ide", true},
		{"https://registry.example.com", "registry.example.com.evil.test/team/ide", false},
		{"https://registry.example.com", "other.test/registry.example.com/ide", false},
		{"https://registry.example.com", "registry.example.com:5443/team/ide", false},
		{"https://docker.io", "team/ide", true},
		{"https://index.docker.io", "ide", true},
		{"https://registry-1.docker.io", "docker.io/team/ide", true},
		{"https://registry.example.com", "https://registry.example.com/team/ide", false},
	} {
		t.Run(tc.endpoint+"/"+tc.image, func(t *testing.T) {
			m := Metadata{Kind: Registry, Status: "active", Endpoint: tc.endpoint}
			image := tc.image + "@sha256:" + strings.Repeat("a", 64)
			require.Equal(t, tc.matches, MatchesRegistryImage(m, image))
			m.Status = "revoked"
			require.False(t, MatchesRegistryImage(m, image))
			m.Status, m.Kind = "active", GitHTTPS
			require.False(t, MatchesRegistryImage(m, image))
		})
	}
}
