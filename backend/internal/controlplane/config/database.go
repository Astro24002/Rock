package config

import (
	"database/sql"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func (d Database) OpenSQL() (*sql.DB, error) {
	return sql.Open("pgx", d.DSN)
}

func (d Database) Dialector(pool *sql.DB) gorm.Dialector {
	cfg := postgres.Config{DSN: d.DSN}
	if pool != nil {
		cfg.Conn = pool
	}
	return postgres.New(cfg)
}
