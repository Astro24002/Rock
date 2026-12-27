package platformartifact

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateSourceUsesOnlyRegisteredOCIEndpoints(t *testing.T) {
	registries := []Registry{
		{Key: "internal", Endpoint: "https://registry.example:5443"},
		{Key: "docker", Endpoint: "https://registry-1.docker.io"},
	}
	for _, tc := range []struct {
		image, key string
		wantError  error
	}{
		{"registry.example:5443/team/api:v1", "internal", nil},
		{"registry.example:5443.evil.test/team/api:v1", "", ErrReference},
		{"registry.example:5444/team/api:v1", "", ErrRegistry},
		{"http://registry.example/team/api:v1", "", ErrReference},
		{"registry-1.docker.io/team/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "docker", nil},
		{"https://user:pass@registry.example/team/api:v1", "", ErrReference},
	} {
		key, err := ValidateSource(tc.image, registries)
		if tc.wantError != nil {
			require.ErrorIs(t, err, tc.wantError)
		} else {
			require.NoError(t, err)
		}
		require.Equal(t, tc.key, key)
	}
}

func TestValidateTargetConstrainedToAuthorizedRepositoryPrefix(t *testing.T) {
	endpoint := "https://registry.example:5443"
	for _, tc := range []struct {
		image, namespace string
		wantError        error
	}{
		{"registry.example:5443/team/api:v1", "team", nil},
		{"registry.example:5443/team/nested/api:v1", "team", nil},
		{"registry.example:5443/team2/api:v1", "team", ErrTarget},
		{"registry.example:5443/team:v1", "team", ErrTarget},
		{"other.example/team/api:v1", "team", ErrRegistry},
		{"registry.example:5443/team/api", "team", ErrReference},
		{"registry.example:5443/team/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "team", ErrReference},
		{"registry.example:5443/team/api:latest", "", ErrTarget},
	} {
		err := ValidateTarget(tc.image, endpoint, tc.namespace)
		if tc.wantError != nil {
			require.ErrorIs(t, err, tc.wantError)
		} else {
			require.NoError(t, err)
		}
	}
}
