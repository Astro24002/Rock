package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"rock/internal/controlplane/aimodel"
	"rock/internal/controlplane/config"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/environmentbuild"
	"rock/internal/controlplane/environmentcheck"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/workspaceruntime"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "model-install" {
		if err := aimodel.InstallRuntimeInput(); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if len(os.Args) > 1 && os.Args[1] == "model-probe" {
		os.Exit(aimodel.Probe(context.Background()))
	}
	if len(os.Args) > 1 && os.Args[1] == "model-run" {
		err := aimodel.RunCLI(context.Background(), os.Args[2:])
		aimodel.PrintRuntimeError(err)
		os.Exit(1)
	}
	if len(os.Args) > 1 && os.Args[1] == "probe" {
		flags := flag.NewFlagSet("probe", flag.ExitOnError)
		ideURL := flags.String("ide-url", "", "")
		sshAddress := flags.String("ssh-address", "", "")
		_ = flags.Parse(os.Args[2:])
		os.Exit(workspaceruntime.ProbeServices(context.Background(), *ideURL, *sshAddress))
	}
	if err := run(); err != nil {
		log.Print("workspace worker stopped: ", err)
		os.Exit(1)
	}
}

func run() error {
	once := flag.Bool("once", false, "process at most one runtime, check or build event")
	registry := flag.String("image-registry-prefix", os.Getenv("ROCK_ENVIRONMENT_IMAGE_REGISTRY_PREFIX"), "operator-managed registry repository prefix")
	gitHelper := flag.String("git-helper-image", os.Getenv("ROCK_WORKSPACE_GIT_HELPER_IMAGE"), "operator-managed trusted Git preparation image")
	socket := flag.String("docker-socket", "/var/run/docker.sock", "local Docker Engine Unix socket")
	namespace := flag.String("namespace", "rock-local", "resource ownership namespace")
	gateway := flag.String("gateway-container", "", "owned gateway container to attach to Workspace networks")
	backend := flag.String("workspace-backend", "docker", "default Workspace backend for new records (docker or kubernetes)")
	kubeConfig := flag.String("kubernetes-runtime-config", os.Getenv("ROCK_WORKSPACE_KUBERNETES_CONFIG_FILE"), "operator-managed Kubernetes Workspace JSON configuration")
	flag.Parse()
	if *backend != "docker" && *backend != "kubernetes" {
		return errors.New("invalid default Workspace backend")
	}
	var kubernetes *workspaceruntime.PlatformKubernetes
	if *kubeConfig != "" {
		options, err := workspaceruntime.LoadKubernetesOptions(*kubeConfig)
		if err != nil {
			return err
		}
		kubernetes = &workspaceruntime.PlatformKubernetes{Options: options}
	}
	if *backend == "kubernetes" && kubernetes == nil {
		return errors.New("Kubernetes Workspace backend requires runtime configuration")
	}
	if *registry != "" && !workspaceruntime.ValidRegistryPrefix(*registry) {
		return errors.New("invalid environment image registry prefix")
	}
	cfg, err := config.LoadDatabase()
	if err != nil {
		return err
	}
	if cfg.MaxOpenConns < 3 {
		return errors.New("workspace worker requires at least three database connections for execution locks and lease renewal")
	}
	db, err := gorm.Open(mysql.Open(cfg.DSN), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return errors.New("open worker database")
	}
	sqlDB, err := db.DB()
	if err != nil {
		return errors.New("get worker database connection")
	}
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(cfg.MaxOpenConns)
	sqlDB.SetMaxIdleConns(cfg.MaxIdleConns)
	sqlDB.SetConnMaxLifetime(cfg.ConnMaxLifetime)
	sqlDB.SetConnMaxIdleTime(cfg.ConnMaxIdleTime)
	executable, err := os.Executable()
	if err != nil {
		return errors.New("locate worker executable")
	}
	provider, err := workspaceruntime.NewDocker(*socket, *namespace, executable)
	if err != nil {
		return err
	}
	provider.GatewayContainer = *gateway
	provider.RegistryPrefix = *registry
	provider.GitHelperImage = *gitHelper
	vault, err := credential.LoadVault(os.Getenv("ROCK_CREDENTIAL_KEYRING_FILE"))
	if err != nil {
		return err
	}
	repository := persistence.NewRepository(db)
	provider.GitCredentials = persistence.NewWorkspaceGitCredentials(repository, vault)
	provider.RegistryCredentials = persistence.NewRuntimeRegistryCredentials(repository, vault)
	provider.ModelCredentials = persistence.NewModelCredentials(repository, vault)
	if kubernetes != nil {
		kubernetes.GitCredentials = provider.GitCredentials
		kubernetes.RegistryCredentials = provider.RegistryCredentials
	}
	router := workspaceruntime.RuntimeRouter{DefaultBackend: *backend, Docker: provider}
	if kubernetes != nil {
		router.Kubernetes = kubernetes
	}
	worker := workspaceruntime.Worker{Store: repository, Provider: router}
	checks := environmentcheck.Worker{Store: repository, Provider: provider}
	builds := environmentbuild.Worker{Store: repository, Provider: provider}
	models := aimodel.Worker{Store: repository, Provider: provider}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	log.Print("workspace worker started; default backend=", *backend, "; Docker namespace=", *namespace)
	if kubernetes != nil {
		log.Print("Kubernetes Workspace adapter configured; namespace=", kubernetes.Options.Namespace)
	}
	if !*once {
		done := make(chan struct{})
		defer func() { stop(); <-done }()
		go func() {
			defer close(done)
			ticker := time.NewTicker(5 * time.Second)
			defer ticker.Stop()
			for {
				if err := provider.ReconcileHealth(ctx, repository); err != nil && ctx.Err() == nil {
					log.Print("workspace health reconciliation failed; will retry")
				}
				if kubernetes != nil {
					if err := kubernetes.ReconcileHealth(ctx, repository); err != nil && ctx.Err() == nil {
						log.Print("Kubernetes Workspace health reconciliation failed; will retry")
					}
				}
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}()
	}
	nextGatewayCheck := time.Time{}
	nextSSHCheck := time.Time{}
	for {
		if !*once && (*gateway != "" || kubernetes != nil) && time.Now().After(nextSSHCheck) {
			check, cancel := context.WithTimeout(ctx, 30*time.Second)
			if *gateway != "" {
				if err := provider.ReconcileSSH(check, repository); err != nil {
					log.Print("Docker SSH public key synchronization failed; will retry")
				}
			}
			if kubernetes != nil {
				if err := kubernetes.ReconcileSSH(check, repository); err != nil {
					log.Print("Kubernetes SSH public key synchronization failed; will retry")
				}
			}
			cancel()
			nextSSHCheck = time.Now().Add(10 * time.Second)
		}
		if !*once && *gateway != "" && time.Now().After(nextGatewayCheck) {
			check, cancel := context.WithTimeout(ctx, 30*time.Second)
			if err := provider.ReconcileGateway(check); err != nil {
				log.Print("gateway network reconciliation failed; will retry")
			}
			cancel()
			nextGatewayCheck = time.Now().Add(30 * time.Second)
		}
		err = worker.RunOnce(ctx)
		if errors.Is(err, workspaceruntime.ErrNoWork) {
			err = checks.RunOnce(ctx)
		}
		if errors.Is(err, environmentcheck.ErrNoWork) {
			err = builds.RunOnce(ctx)
		}
		if *once {
			if errors.Is(err, environmentbuild.ErrNoWork) {
				err = models.RunOnce(ctx)
			}
			if errors.Is(err, aimodel.ErrNoWork) {
				return nil
			}
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, environmentbuild.ErrNoWork) {
			err = models.RunOnce(ctx)
		}
		if err != nil && !errors.Is(err, aimodel.ErrNoWork) {
			log.Print("workspace worker cycle failed; will retry")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(2 * time.Second):
		}
	}
}
