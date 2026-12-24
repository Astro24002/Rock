package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/artifact"
	"rock/internal/controlplane/authn"
	"rock/internal/controlplane/authorization"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/config"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/environmentbuild"
	"rock/internal/controlplane/httpapi"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/repobrowse"
	"rock/internal/controlplane/resources"
	"rock/internal/controlplane/scope"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/telemetry"
	"rock/internal/controlplane/verification"
	"rock/internal/controlplane/workspaceaccess"
)

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now().UTC() }

func main() {
	var level slog.LevelVar
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: &level})).With("service", "rock-server"))
	if err := run(&level); err != nil {
		slog.Error("server failed", "error", err)
		os.Exit(1)
	}
	slog.Info("server stopped")
}

func run(level *slog.LevelVar) error {
	cfg, err := config.LoadRuntime()
	if err != nil {
		return fmt.Errorf("load control-plane configuration: %w", err)
	}
	if err := level.UnmarshalText([]byte(cfg.LogLevel)); err != nil {
		return err
	}
	slog.Info("server starting", "mode", cfg.Mode, "log_level", level.Level().String())
	if cfg.Mode == "debug" {
		gin.SetMode(gin.DebugMode)
	} else {
		gin.SetMode(gin.ReleaseMode)
	}
	if prefix := os.Getenv("ROCK_ENVIRONMENT_IMAGE_REGISTRY_PREFIX"); prefix != "" && !environmentbuild.ValidRegistryPrefix(prefix) {
		return errors.New("invalid environment image registry prefix")
	}

	db, err := openDatabase(cfg.Database)
	if err != nil {
		return err
	}
	sqlDB, err := db.DB()
	if err != nil {
		return errors.New("get control-plane database connection")
	}
	defer sqlDB.Close()
	slog.Info("database connected")
	slog.Debug("database pool configured", "max_open", cfg.Database.MaxOpenConns, "max_idle", cfg.Database.MaxIdleConns)

	clock := systemClock{}
	repository := persistence.NewRepository(db)
	legacy := resources.New(os.Getenv("ROCK_RESOURCE_POLICY_FILE"))
	if err := repository.EnsurePlatformTeam(context.Background(), clock.Now().UTC(), legacy.Namespaces); err != nil {
		return fmt.Errorf("initialize platform team: %w", err)
	}
	if err := repository.ImportNamespacePolicy(context.Background(), legacy.LegacyGrants); err != nil {
		return fmt.Errorf("import legacy namespace policy: %w", err)
	}
	repository.VerificationPolicies, err = verification.LoadPolicies(os.Getenv("ROCK_VERIFICATION_POLICIES_FILE"))
	if err != nil {
		return fmt.Errorf("load project verification policies: %w", err)
	}
	if err := account.ValidateOrigin(os.Getenv("ROCK_CONTROL_PLANE_PUBLIC_ORIGIN")); err != nil {
		return err
	}
	accessConfig, err := workspaceaccess.LoadConfig()
	if err != nil {
		return err
	}
	vault, err := credential.LoadVault(os.Getenv("ROCK_CREDENTIAL_KEYRING_FILE"))
	if err != nil {
		return err
	}
	browser := repobrowse.New(persistence.NewRepositoryBrowserSource(repository, vault))
	source, err := telemetry.New(os.Getenv("ROCK_PROMETHEUS_URL"), os.Getenv("ROCK_LOKI_URL"), os.Getenv("ROCK_ALERTMANAGER_URL"), os.Getenv("ROCK_JAEGER_URL"))
	if err != nil {
		return fmt.Errorf("configure telemetry sources: %w", err)
	}
	router := buildRouterWithBrowser(repository, nil, clock, vault, browser, source, accessConfig)
	srv := &http.Server{
		Addr: cfg.HTTPAddress, Handler: router,
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	syncDone := make(chan struct{})
	go func() {
		defer close(syncDone)
		browser.Run(ctx)
	}()
	defer func() { stop(); <-syncDone }()
	historyDone := make(chan struct{})
	go func() {
		defer close(historyDone)
		history := resources.History{Reader: resources.NewManaged(repository), Store: repository, Vault: vault}
		history.Run(ctx)
	}()
	defer func() { stop(); <-historyDone }()
	ciDone := make(chan struct{})
	go func() {
		defer close(ciDone)
		controller := &projectci.Controller{Store: persistence.NewProjectCIStore(repository, vault), Client: projectci.NewArgoClient(nil)}
		controller.Run(ctx)
	}()
	defer func() { stop(); <-ciDone }()
	artifactDone := make(chan struct{})
	go func() {
		defer close(artifactDone)
		checks := artifact.Controller{Store: persistence.NewProjectCIStore(repository, vault)}
		checks.Run(ctx)
	}()
	defer func() { stop(); <-artifactDone }()
	verifyDone := make(chan struct{})
	go func() {
		defer close(verifyDone)
		controller := projectci.VerificationController{Store: persistence.NewProjectCIStore(repository, vault), Client: projectci.NewArgoClient(nil)}
		controller.Run(ctx)
	}()
	defer func() { stop(); <-verifyDone }()
	if os.Getenv("ROCK_RUNTIME_OBSERVER") == "true" {
		done := make(chan struct{})
		go func() {
			defer close(done)
			persistence.NewProjectCIStore(repository, vault).RunObserver(ctx)
		}()
		defer func() { stop(); <-done }()
	}
	if os.Getenv("ROCK_DIRECT_DEPLOYMENTS") == "true" {
		done := make(chan struct{})
		go func() {
			defer close(done)
			controller := delivery.Controller{Store: persistence.NewProjectCIStore(repository, vault)}
			controller.Run(ctx)
		}()
		defer func() { stop(); <-done }()
	}
	listener, err := net.Listen("tcp", srv.Addr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	slog.Info("HTTP server listening", "address", listener.Addr().String())
	serveErrors := make(chan error, 1)
	go func() { serveErrors <- srv.Serve(listener) }()

	select {
	case <-ctx.Done():
		slog.Info("server stopping")
	case err := <-serveErrors:
		if !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve control-plane API: %w", err)
		}
		return nil
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shut down control-plane API: %w", err)
	}
	return nil
}

func buildRouter(repository *persistence.Repository, authenticator authn.Authenticator, clock interface{ Now() time.Time }, accessConfigs ...workspaceaccess.Config) *gin.Engine {
	return buildRouterWithVault(repository, authenticator, clock, nil, accessConfigs...)
}
func buildRouterWithVault(repository *persistence.Repository, authenticator authn.Authenticator, clock interface{ Now() time.Time }, vault *credential.Vault, accessConfigs ...workspaceaccess.Config) *gin.Engine {
	source, _ := telemetry.New("", "", "")
	return buildRouterWithBrowser(repository, authenticator, clock, vault, repobrowse.New(persistence.NewRepositoryBrowserSource(repository, vault)), source, accessConfigs...)
}

func buildRouterWithBrowser(repository *persistence.Repository, authenticator authn.Authenticator, clock interface{ Now() time.Time }, vault *credential.Vault, browser *repobrowse.Service, source *telemetry.Client, accessConfigs ...workspaceaccess.Config) *gin.Engine {
	authorizer := authorization.NewService(repository, repository, clock)
	prefix := os.Getenv("ROCK_ENVIRONMENT_IMAGE_REGISTRY_PREFIX")
	commands := command.NewService(repository, authorizer, clock).WithCredentialVault(vault).WithEnvironmentRegistryPrefix(prefix)
	var access *workspaceaccess.Service
	if len(accessConfigs) > 0 && accessConfigs[0].Enabled() {
		access = &workspaceaccess.Service{Store: repository, Config: accessConfigs[0]}
	}
	projectStore := persistence.NewProjectCIStore(repository, vault)
	argo := projectci.NewArgoClient(nil)
	reader := resources.NewManaged(repository)
	return httpapi.NewRouter(httpapi.Dependencies{
		Resources:           reader,
		ResourceHistory:     &resources.History{Reader: reader, Store: repository, Vault: vault},
		ResourceCreator:     &resources.Creator{Reader: reader, Store: repository},
		ResourceEditor:      &resources.Editor{Reader: reader, Store: repository},
		NamespaceReader:     reader,
		NamespaceStore:      repository,
		ResourceStore:       projectStore,
		HeadlampDisabled:    os.Getenv("ROCK_HEADLAMP_ENABLED") == "false",
		HeadlampURL:         os.Getenv("ROCK_HEADLAMP_URL"),
		HeadlampTokenFile:   os.Getenv("ROCK_HEADLAMP_TOKEN_FILE"),
		DiscoveryStore:      projectStore,
		DirectDeployments:   os.Getenv("ROCK_DIRECT_DEPLOYMENTS") == "true",
		RuntimeLogs:         os.Getenv("ROCK_RUNTIME_LOGS") == "true",
		Telemetry:           &persistence.TelemetryStore{Repository: repository, Source: source},
		ApplicationCommands: commands, ApplicationQueries: repository,
		SystemArgoQueries: repository, SystemArgoCommands: commands,
		ProjectCIQueries: repository, ProjectCICommands: commands, ProjectCIAccess: projectStore, ProjectCIClient: argo, ProjectCILogs: argo,
		RepositoryBrowser: browser,
		Accounts:          &account.Service{Store: repository, Clock: clock}, AccountDirectory: repository, AccountCommands: commands, TeamInvitees: repository, DeploymentKeys: repository, DeploymentKeyCommands: commands, PublicOrigin: os.Getenv("ROCK_CONTROL_PLANE_PUBLIC_ORIGIN"),
		EnvironmentRegistryPrefix: prefix,
		Credentials:               repository, CredentialCommands: commands,
		SSHKeys: repository, SSHKeyCommands: commands,
		Authenticator:                  authenticator,
		Identity:                       identity.NewService(repository),
		Teams:                          team.NewService(repository, clock),
		Scope:                          scope.NewResolver(repository, clock),
		PlatformRoles:                  repository,
		Clock:                          clock,
		Readiness:                      repository,
		Commands:                       commands,
		Projects:                       repository,
		ProjectCommands:                commands,
		ProjectCredentialCommands:      commands,
		Workspaces:                     repository,
		WorkspaceCommands:              commands,
		WorkspaceAccess:                access,
		DevelopmentEnvironments:        repository,
		DevelopmentEnvironmentCommands: commands,
		Models:                         repository, ModelCommands: commands,
		EnvironmentChecks: repository, EnvironmentCheckCommands: commands,
		EnvironmentBuilds: repository, EnvironmentBuildCommands: commands,
	})
}

// A new Pod can start before its network policy permits connections to MariaDB.
// Only retry the initial ping, never a migration or a controller command.
func waitForDatabase(ctx context.Context, ping func(context.Context) error, delay time.Duration) error {
	for {
		err := ping(ctx)
		var network net.Error
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !errors.As(err, &network) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

func openDatabase(cfg config.Database) (*gorm.DB, error) {
	sqlDB, err := sql.Open("mysql", cfg.DSN)
	if err != nil {
		return nil, errors.New("open control-plane database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if err := waitForDatabase(ctx, sqlDB.PingContext, time.Second); err != nil {
		sqlDB.Close()
		return nil, errors.New("connect to control-plane database")
	}
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: sqlDB, DSN: cfg.DSN}), &gorm.Config{Logger: databaseLogger{logger.Discard}})
	if err != nil {
		sqlDB.Close()
		return nil, errors.New("open control-plane database")
	}
	sqlDB.SetMaxOpenConns(cfg.MaxOpenConns)
	sqlDB.SetMaxIdleConns(cfg.MaxIdleConns)
	sqlDB.SetConnMaxLifetime(cfg.ConnMaxLifetime)
	sqlDB.SetConnMaxIdleTime(cfg.ConnMaxIdleTime)
	return db, nil
}

// GORM's default trace includes SQL with interpolated user and credential values.
type databaseLogger struct{ logger.Interface }

func (databaseLogger) Trace(ctx context.Context, start time.Time, _ func() (string, int64), err error) {
	duration := time.Since(start)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		slog.ErrorContext(ctx, "database query failed", "error_type", fmt.Sprintf("%T", err), "duration_ms", duration.Milliseconds())
	} else if duration >= 200*time.Millisecond {
		slog.WarnContext(ctx, "slow database query", "duration_ms", duration.Milliseconds())
	}
}
