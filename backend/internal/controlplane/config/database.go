package config

import (
	"database/sql"
	"strings"

	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// Existing installations use the native MySQL DSN. PostgreSQL installations
// use a URI, so bootstrap and the server select the same driver without a flag.
func (d Database) postgres() bool {
	return strings.HasPrefix(d.DSN, "postgres://") || strings.HasPrefix(d.DSN, "postgresql://")
}

func (d Database) OpenSQL() (*sql.DB, error) {
	if d.postgres() {
		return sql.Open("pgx", d.DSN)
	}
	return sql.Open("mysql", d.DSN)
}

func (d Database) Dialector(pool *sql.DB) gorm.Dialector {
	if d.postgres() {
		cfg := postgres.Config{DSN: d.DSN}
		if pool != nil {
			cfg.Conn = pool
		}
		return postgres.New(cfg)
	}
	cfg := mysql.Config{DSN: d.DSN}
	if pool != nil {
		cfg.Conn = pool
	}
	return mysql.New(cfg)
}
