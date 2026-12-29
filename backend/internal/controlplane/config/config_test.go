package config_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/config"
)

func TestLoadRuntimeRequiresIndependentConfiguration(t *testing.T) {
	clearConfig(t)
	t.Setenv("ROCK_CONTROL_PLANE_DATABASE_DSN", "postgres://localhost/rock")

	got, err := config.LoadRuntime()
	require.NoError(t, err)
	require.Equal(t, ":8090", got.HTTPAddress)
	require.Equal(t, 25, got.Database.MaxOpenConns)
	require.Equal(t, 5, got.Database.MaxIdleConns)
}

func TestLoadDatabaseDoesNotRequireIdentityConfiguration(t *testing.T) {
	clearConfig(t)
	t.Setenv("ROCK_CONTROL_PLANE_DATABASE_DSN", "postgresql://localhost/rock")
	t.Setenv("ROCK_CONTROL_PLANE_DATABASE_MAX_OPEN_CONNS", "40")
	t.Setenv("ROCK_CONTROL_PLANE_DATABASE_MAX_IDLE_CONNS", "8")

	got, err := config.LoadDatabase()
	require.NoError(t, err)
	require.Equal(t, "postgresql://localhost/rock", got.DSN)
	require.Equal(t, 40, got.MaxOpenConns)
	require.Equal(t, 8, got.MaxIdleConns)
}

func TestLoadRuntimeRejectsMissingRequiredValues(t *testing.T) {
	tests := []struct {
		name  string
		unset string
	}{
		{name: "database dsn", unset: "ROCK_CONTROL_PLANE_DATABASE_DSN"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearConfig(t)
			t.Setenv("ROCK_CONTROL_PLANE_DATABASE_DSN", "postgres://localhost/rock")
			t.Setenv(tt.unset, "")
			_, err := config.LoadRuntime()
			require.Error(t, err)
		})
	}
}

func TestLoadRuntimeIgnoresRemovedIdentityTokenConfiguration(t *testing.T) {
	clearConfig(t)
	t.Setenv("ROCK_CONTROL_PLANE_DATABASE_DSN", "postgres://localhost/rock")
	t.Setenv("ROCK_CONTROL_PLANE_JWT_PUBLIC_KEY_FILE", "relative.pem")
	_, err := config.LoadRuntime()
	require.NoError(t, err)
}

func TestLoadDatabaseRejectsInvalidPoolValues(t *testing.T) {
	clearConfig(t)
	t.Setenv("ROCK_CONTROL_PLANE_DATABASE_DSN", "postgres://localhost/rock")
	t.Setenv("ROCK_CONTROL_PLANE_DATABASE_MAX_OPEN_CONNS", "0")
	_, err := config.LoadDatabase()
	require.Error(t, err)
}

func TestLoadDatabaseRejectsLegacyDSN(t *testing.T) {
	t.Setenv("ROCK_CONTROL_PLANE_DATABASE_DSN", "rock:password@tcp(localhost:3306)/rock")
	_, err := config.LoadDatabase()
	require.ErrorContains(t, err, "PostgreSQL URL")
}

func TestLoadRuntimeIgnoresLegacyAuthenticationEnvironment(t *testing.T) {
	clearConfig(t)
	t.Setenv("ROCK_JWT_SECRET", "legacy-secret")
	t.Setenv("ROCK_ADMIN_USERNAME", "legacy-admin")
	_, err := config.LoadRuntime()
	require.Error(t, err)
}

func clearConfig(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"ROCK_CONTROL_PLANE_DATABASE_DSN", "ROCK_CONTROL_PLANE_DATABASE_MAX_OPEN_CONNS",
		"ROCK_CONTROL_PLANE_DATABASE_MAX_IDLE_CONNS", "ROCK_CONTROL_PLANE_DATABASE_CONN_MAX_LIFETIME_SECONDS",
		"ROCK_CONTROL_PLANE_DATABASE_CONN_MAX_IDLE_TIME_SECONDS", "ROCK_CONTROL_PLANE_HTTP_ADDRESS",
		"ROCK_CONTROL_PLANE_JWT_ISSUER", "ROCK_CONTROL_PLANE_JWT_AUDIENCE", "ROCK_CONTROL_PLANE_JWT_PUBLIC_KEY_FILE",
	} {
		t.Setenv(key, "")
	}
}
