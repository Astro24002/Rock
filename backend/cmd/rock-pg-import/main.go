// Command rock-pg-import copies an offline MariaDB schema 71 or 72 into a new PostgreSQL database.
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"rock/controlplane/postgresql"
)

func main() {
	apply := flag.Bool("apply", false, "commit after verification (default rolls back)")
	flag.Parse()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := migrate(ctx, *apply); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

type table struct {
	name        string
	cols, types []string
	identity    string
}

func migrate(ctx context.Context, apply bool) error {
	conf, err := mysql.ParseDSN(os.Getenv("ROCK_IMPORT_MARIADB_DSN"))
	uri := os.Getenv("ROCK_IMPORT_POSTGRES_URL")
	if err != nil || conf.DBName == "" || !(strings.HasPrefix(uri, "postgres://") || strings.HasPrefix(uri, "postgresql://")) {
		return errors.New("set ROCK_IMPORT_MARIADB_DSN and ROCK_IMPORT_POSTGRES_URL")
	}
	conf.ParseTime, conf.Loc, conf.MultiStatements = true, time.UTC, false
	src, err := sql.Open("mysql", conf.FormatDSN())
	if err != nil {
		return errors.New("invalid source configuration")
	}
	defer src.Close()
	reader, err := src.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return errors.New("cannot start read-only MariaDB transaction")
	}
	defer reader.Rollback()
	var valid bool
	var version int
	if err := reader.QueryRowContext(ctx, `SELECT MAX(version), COUNT(*)=1 AND MAX(dirty)=0 FROM schema_migrations`).Scan(&version, &valid); err != nil || !valid || (version != 71 && version != 72) {
		return errors.New("source must be clean MariaDB schema 71 or 72")
	}
	dst, err := pgx.Connect(ctx, uri)
	if err != nil {
		return errors.New("cannot connect to target")
	}
	defer dst.Close(context.Background())
	tx, err := dst.Begin(ctx)
	if err != nil {
		return errors.New("cannot start PostgreSQL transaction")
	}
	defer tx.Rollback(context.Background())
	if err := tx.QueryRow(ctx, `SELECT current_setting('server_version_num')::integer / 10000 = 18 AND NOT EXISTS
		(SELECT FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
		 WHERE n.nspname !~ '^pg_' AND n.nspname <> 'information_schema')`).Scan(&valid); err != nil || !valid {
		return errors.New("target must be an empty PostgreSQL 18 database")
	}
	// Seed rows are part of a fresh installation only. Copy the actual values
	// from the source instead, within the same uncommitted schema transaction.
	baseline := postgresql.Baseline71
	if version == 72 {
		baseline += "\n" + postgresql.Pipeline72
	}
	_, err = tx.Exec(ctx, `SET LOCAL search_path = public; `+baseline+`
		SET CONSTRAINTS ALL DEFERRED;
		DELETE FROM account_admin_guards; DELETE FROM namespace_policy_imports;
		DELETE FROM environment_types; DELETE FROM history_settings;`)
	if err != nil {
		return errors.New("cannot initialize PostgreSQL baseline")
	}
	rows, err := tx.Query(ctx, `SELECT table_name,column_name,data_type,is_identity FROM information_schema.columns
		WHERE table_schema='public' AND is_generated='NEVER' ORDER BY table_name,ordinal_position`)
	if err != nil {
		return errors.New("cannot inspect target")
	}
	var tables []table
	for rows.Next() {
		var name, col, typ, identity string
		if err := rows.Scan(&name, &col, &typ, &identity); err != nil {
			return errors.New("cannot read target columns")
		}
		if len(tables) == 0 || tables[len(tables)-1].name != name {
			tables = append(tables, table{name: name})
		}
		t := &tables[len(tables)-1]
		t.cols = append(t.cols, col)
		t.types = append(t.types, typ)
		if identity == "YES" {
			t.identity = col
		}
	}
	var count int
	if rows.Err() != nil || len(tables) != 84 || reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name<>'schema_migrations'`).Scan(&count) != nil || count != len(tables) {
		return errors.New("table inventory mismatch; use dedicated Rock databases")
	}
	if err := checkColumns(ctx, reader, tables); err != nil {
		return err
	}
	var total int64
	for _, t := range tables {
		n, err := copyTable(ctx, reader, tx, t)
		if err != nil {
			return fmt.Errorf("%s: %w", t.name, err)
		}
		total += n
	}
	_, err = tx.Exec(ctx, `SET CONSTRAINTS ALL IMMEDIATE;
		CREATE TABLE schema_migrations (version bigint PRIMARY KEY, dirty boolean NOT NULL)`)
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO schema_migrations VALUES ($1,false)`, version)
	}
	if err != nil {
		return errors.New("foreign key or schema verification failed")
	}
	if apply {
		if err := tx.Commit(ctx); err != nil {
			return errors.New("commit not confirmed; verify target before retrying")
		}
	} else if err := tx.Rollback(ctx); err != nil {
		return errors.New("dry run rollback not confirmed")
	}
	fmt.Printf("schema=%d tables=%d rows=%d committed=%t\n", version, len(tables), total, apply)
	return nil
}

func checkColumns(ctx context.Context, src *sql.Tx, tables []table) error {
	// Reject local schema extensions rather than silently losing their contents.
	type column struct{ table, name string }
	expected := make(map[column]bool)
	for _, t := range tables {
		for _, name := range t.cols {
			expected[column{t.name, name}] = true
		}
	}
	rows, err := src.QueryContext(ctx, `SELECT table_name, column_name FROM information_schema.columns
		WHERE table_schema=DATABASE() AND table_name<>'schema_migrations' AND is_generated='NEVER'`)
	if err != nil {
		return errors.New("cannot inspect MariaDB columns")
	}
	defer rows.Close()
	for rows.Next() {
		var c column
		if rows.Scan(&c.table, &c.name) != nil || !expected[c] {
			return errors.New("unexpected column in MariaDB source")
		}
		delete(expected, c)
	}
	if rows.Err() != nil || len(expected) != 0 {
		return errors.New("incomplete MariaDB source")
	}
	return nil
}

func copyTable(ctx context.Context, src *sql.Tx, dst pgx.Tx, t table) (int64, error) {
	// Names originate in the embedded baseline, not in the source catalog.
	rows, err := src.QueryContext(ctx, "SELECT `"+strings.Join(t.cols, "`,`")+"` FROM `"+t.name+"`")
	if err != nil {
		return 0, errors.New("cannot select expected source columns")
	}
	defer rows.Close()
	var read int64
	stream := pgx.CopyFromFunc(func() ([]any, error) {
		if !rows.Next() {
			return nil, rows.Err()
		}
		values := make([]any, len(t.cols))
		ptr := make([]any, len(values))
		for i := range ptr {
			ptr[i] = &values[i]
		}
		if err := rows.Scan(ptr...); err != nil {
			return nil, err
		}
		for i, v := range values {
			if v == nil {
				continue
			}
			if b, ok := v.([]byte); ok && t.types[i] != "bytea" {
				v = string(b)
				values[i] = v
			}
			switch t.types[i] {
			case "boolean":
				s := fmt.Sprint(v)
				if s != "0" && s != "1" {
					return nil, errors.New("not boolean")
				}
				values[i] = s == "1"
			case "integer", "bigint", "smallint":
				n, err := strconv.ParseInt(fmt.Sprint(v), 10, 64)
				if err != nil {
					return nil, err
				}
				values[i] = n
			case "timestamp with time zone":
				if date, ok := v.(time.Time); !ok || date.IsZero() {
					return nil, errors.New("invalid timestamp")
				}
			}
		}
		read++
		return values, nil
	})
	n, err := dst.CopyFrom(ctx, pgx.Identifier{"public", t.name}, t.cols, stream)
	if err != nil || read != n {
		return 0, errors.New("copy failed; check types and constraints")
	}
	var copied int64
	if err := dst.QueryRow(ctx, "SELECT COUNT(*) FROM "+pgx.Identifier{t.name}.Sanitize()).Scan(&copied); err != nil || copied != n {
		return 0, errors.New("row count mismatch")
	}
	if t.identity != "" && n > 0 {
		_, err = dst.Exec(ctx, `SELECT setval(pg_get_serial_sequence($1,$2), MAX(`+pgx.Identifier{t.identity}.Sanitize()+`)) FROM `+pgx.Identifier{t.name}.Sanitize(), t.name, t.identity)
		if err != nil {
			return 0, errors.New("cannot restore identity sequence")
		}
	}
	return n, nil
}
