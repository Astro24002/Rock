package testkit

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"os"
	"testing"

	driver "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"rock/internal/controlplane/credential"
)

// DrillDB deliberately ignores the normal control-plane database and keyring.
func DrillDB(t *testing.T) (*gorm.DB, *credential.Vault) {
	t.Helper()
	dsn := os.Getenv("ROCK_D5_DSN")
	if dsn == "" {
		t.Skip("run make controlplane-delivery-drill")
	}
	cfg, err := driver.ParseDSN(dsn)
	require.NoError(t, err)
	host, _, err := net.SplitHostPort(cfg.Addr)
	require.NoError(t, err)
	require.True(t, cfg.Net == "tcp" && host == "127.0.0.1" && cfg.User == "rock" && cfg.DBName == "rock_d5", "expected disposable local drill database")
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sql, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { sql.Close() })
	var name string
	require.NoError(t, db.Raw("SELECT DATABASE()").Scan(&name).Error)
	require.Equal(t, "rock_d5", name)
	var version int
	require.NoError(t, db.Raw("SELECT version FROM schema_migrations WHERE dirty=0").Scan(&version).Error)
	require.GreaterOrEqual(t, version, 52)
	key, err := hex.DecodeString(os.Getenv("ROCK_D5_KEY"))
	require.NoError(t, err)
	commitment := sha256.Sum256(key)
	vault, err := credential.NewVault(credential.Keyring{ActiveKeyID: "drill", Keys: map[string][]byte{"drill": key}, IdempotencyKey: commitment[:]})
	require.NoError(t, err)
	return db, vault
}
