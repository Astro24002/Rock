package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/bootstrap"
	"rock/internal/controlplane/config"
	"rock/internal/controlplane/persistence"
)

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now().UTC() }

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "control-plane bootstrap failed:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("controlplane-bootstrap", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	manifestPath := flags.String("manifest", "", "absolute path to bootstrap manifest")
	passwordPath := flags.String("password-file", "", "absolute path to initial administrator password file")
	skipInitialized := flags.Bool("skip-initialized", false, "skip initialization if a login account already exists")
	defaultAdmin := flags.Bool("default-admin", false, "initialize the built-in administrator on an empty installation")
	wait := flags.Bool("wait-database", false, "wait for database connectivity without bootstrapping")
	review := flags.Bool("review-platform-team", false, "review schema 58 platform team without changing data")
	apply := flags.String("apply-platform-team", "", "apply reviewed platform team migration offline using its confirmation")
	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("parse arguments: %w", err)
	}
	if *review || *apply != "" {
		if flags.NArg() != 0 || flags.NFlag() != 1 {
			return errors.New("platform team migration requires exactly one standalone argument")
		}
		cfg, err := config.LoadDatabase()
		if err != nil {
			return err
		}
		db, err := openDatabase(cfg)
		if err != nil {
			return err
		}
		return migratePlatformTeam(ctx, db, *apply, os.Stdout)
	}
	if *wait {
		if flags.NArg() != 0 || *defaultAdmin || *skipInitialized || *manifestPath != "" || *passwordPath != "" {
			return errors.New("-wait-database cannot be combined with bootstrap arguments")
		}
		return waitDatabase(ctx)
	}
	if *defaultAdmin && (*manifestPath != "" || *passwordPath != "") {
		return errors.New("-default-admin cannot be combined with administrator files")
	}
	if flags.NArg() != 0 || !*defaultAdmin && (!filepath.IsAbs(*manifestPath) || !filepath.IsAbs(*passwordPath)) {
		return errors.New("-manifest and -password-file must be absolute paths")
	}

	databaseConfig, err := config.LoadDatabase()
	if err != nil {
		return err
	}
	db, err := openDatabase(databaseConfig)
	if err != nil {
		return err
	}
	return initialize(ctx, db, *manifestPath, *passwordPath, *skipInitialized || *defaultAdmin)
}

func migratePlatformTeam(ctx context.Context, db *gorm.DB, confirmation string, out io.Writer) error {
	var ready int
	if err := db.WithContext(ctx).Raw("SELECT COUNT(*) FROM schema_migrations WHERE version=58 AND dirty=0").Scan(&ready).Error; err != nil || ready != 1 {
		return errors.New("platform team migration requires clean schema 58")
	}
	repo := persistence.NewRepository(db)
	if confirmation != "" {
		if err := repo.ApplyLegacyPlatformTeam(ctx, time.Now().UTC(), confirmation); err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(map[string]string{"applied": confirmation})
	}
	report, err := repo.InventoryLegacyPlatformTeam(ctx, time.Now().UTC())
	if err != nil {
		return err
	}
	action, blockers := report.Review()
	key, err := report.Confirmation()
	if err != nil {
		return err
	}
	if err := json.NewEncoder(out).Encode(map[string]any{
		"inventory": report, "action": action, "blockers": blockers, "confirmation": key,
	}); err != nil {
		return err
	}
	if action == persistence.PlatformTeamBlocked {
		return errors.New("platform team migration blocked; inspect review")
	}
	return nil
}

func waitDatabase(ctx context.Context) error {
	cfg, err := config.LoadDatabase()
	if err != nil {
		return err
	}
	db, err := sql.Open("mysql", cfg.DSN)
	if err != nil {
		return errors.New("invalid database configuration")
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	for {
		// Retry a dropped SYN promptly when the database Service gets its first endpoint.
		attempt, stop := context.WithTimeout(ctx, 3*time.Second)
		err := db.PingContext(attempt)
		stop()
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.New("database not ready")
		case <-time.After(2 * time.Second):
		}
	}
}

func initialize(ctx context.Context, db *gorm.DB, manifestPath, passwordPath string, skipInitialized bool) error {
	// A replacement Pod must start after the one-time bootstrap Secret is removed.
	if skipInitialized {
		var initialized bool
		if err := db.WithContext(ctx).Raw("SELECT EXISTS (SELECT 1 FROM login_accounts)").Scan(&initialized).Error; err != nil {
			return errors.New("check whether login accounts exist")
		}
		if initialized {
			return nil
		}
	}
	if manifestPath == "" && passwordPath == "" {
		manifest := bootstrap.Manifest{PlatformAdmin: true, GrantReference: "initial-administrator"}
		manifest.User.ID = uuid.New()
		manifest.User.Email, manifest.User.DisplayName, manifest.User.ResourceUsername = account.DefaultAdminEmail, "admin", "admin"
		_, err := applyBootstrap(ctx, db, manifest, account.DefaultInitialHash)
		return err
	}
	manifest, err := readManifest(filepath.Clean(manifestPath))
	if err != nil {
		return err
	}
	password, err := os.ReadFile(filepath.Clean(passwordPath))
	if err != nil {
		return errors.New("read initial administrator password file")
	}
	hash, err := account.HashPassword(strings.TrimRight(string(password), "\r\n"))
	clear(password)
	if err != nil {
		return err
	}
	result, err := applyBootstrap(ctx, db, manifest, hash)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		return fmt.Errorf("write bootstrap result: %w", err)
	}
	return nil
}

func applyBootstrap(ctx context.Context, db *gorm.DB, manifest bootstrap.Manifest, hash string) (bootstrap.Result, error) {
	var result bootstrap.Result
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		repo := persistence.NewRepository(tx)
		var err error
		result, err = bootstrap.NewService(repo, systemClock{}).Apply(ctx, manifest)
		if err != nil {
			return err
		}
		return repo.EnsureLoginAccount(ctx, manifest.User.ID, hash, time.Now().UTC())
	})
	return result, err
}

func openDatabase(cfg config.Database) (*gorm.DB, error) {
	db, err := gorm.Open(mysql.Open(cfg.DSN), &gorm.Config{Logger: logger.Default.LogMode(logger.Warn)})
	if err != nil {
		return nil, errors.New("open control-plane database")
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, errors.New("get control-plane database connection")
	}
	sqlDB.SetMaxOpenConns(cfg.MaxOpenConns)
	sqlDB.SetMaxIdleConns(cfg.MaxIdleConns)
	sqlDB.SetConnMaxLifetime(cfg.ConnMaxLifetime)
	sqlDB.SetConnMaxIdleTime(cfg.ConnMaxIdleTime)
	return db, nil
}

func readManifest(path string) (bootstrap.Manifest, error) {
	file, err := os.Open(path)
	if err != nil {
		return bootstrap.Manifest{}, fmt.Errorf("open bootstrap manifest: %w", err)
	}
	defer file.Close()

	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	var manifest bootstrap.Manifest
	if err := decoder.Decode(&manifest); err != nil {
		return bootstrap.Manifest{}, fmt.Errorf("decode bootstrap manifest: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return bootstrap.Manifest{}, errors.New("bootstrap manifest must contain one JSON document")
		}
		return bootstrap.Manifest{}, fmt.Errorf("decode trailing bootstrap manifest data: %w", err)
	}
	return manifest, nil
}
