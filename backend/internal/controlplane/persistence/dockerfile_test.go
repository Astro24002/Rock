package persistence

import (
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/artifact"
	"strings"
	"testing"
)

func TestPlatformArtifactLockedGrant(t *testing.T) {
	db := newTestDB(t)
	var r platformRegistry
	r.Key = "harbor"
	r.Category = "image"
	r.Endpoint = "https://registry.example"
	r.Version = 5
	require.NoError(t, db.Create(&r).Error)
	var g platformGrant
	id := uuid.New()
	g.ID = uuid.NewString()
	g.TeamID = id.String()
	g.RegistryKey = r.Key
	g.Namespace = "team"
	require.NoError(t, db.Create(&g).Error)
	c := artifact.Claim{TeamID: id, RegistryHost: "registry.example", Repository: "team/worker", Namespace: "team", RegistryKey: "platform:" + g.ID, RegistryVersion: r.Version, Digest: "sha256:" + strings.Repeat("a", 64)}
	_, err := checkPlatformGrant(db.Clauses(clause.Locking{Strength: "UPDATE"}), c)
	require.NoError(t, err)
	c.RegistryVersion++
	_, err = checkPlatformGrant(db, c)
	require.ErrorIs(t, err, ErrOCIDenied)
	c.RegistryVersion--
	c.TeamID = uuid.New()
	_, err = checkPlatformGrant(db, c)
	require.ErrorIs(t, err, ErrOCIDenied)
}
