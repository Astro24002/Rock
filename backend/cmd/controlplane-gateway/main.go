package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"golang.org/x/crypto/ssh"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"rock/internal/controlplane/config"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/workspaceaccess"
)

func main() {
	if err := run(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
func run() error {
	address := flag.String("address", ":8093", "Workspace gateway listen address")
	sshAddress := flag.String("ssh-address", ":2223", "SSH jump gateway listen address")
	flag.Parse()
	cfg, err := workspaceaccess.LoadConfig()
	if err != nil {
		return err
	}
	if !cfg.Enabled() {
		return errors.New("Workspace gateway configuration is required")
	}
	database, err := config.LoadDatabase()
	if err != nil {
		return err
	}
	db, err := gorm.Open(mysql.Open(database.DSN), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return errors.New("open gateway database")
	}
	sqlDB, err := db.DB()
	if err != nil {
		return errors.New("get gateway database connection")
	}
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(database.MaxOpenConns)
	sqlDB.SetMaxIdleConns(database.MaxIdleConns)
	sqlDB.SetConnMaxLifetime(database.ConnMaxLifetime)
	sqlDB.SetConnMaxIdleTime(database.ConnMaxIdleTime)
	service := &workspaceaccess.Service{Store: persistence.NewRepository(db), Config: cfg}
	gateway := workspaceaccess.NewGateway(service)
	server := &http.Server{Addr: *address, Handler: gateway, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 1 << 20}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	errorsCh := make(chan error, 2)
	if cfg.SSHEnabled() {
		data, err := os.ReadFile(os.Getenv("ROCK_WORKSPACE_SSH_HOST_KEY_FILE"))
		if err != nil {
			return errors.New("read SSH gateway host key")
		}
		signer, err := ssh.ParsePrivateKey(data)
		if err != nil {
			return errors.New("parse SSH gateway host key")
		}
		public, _, _, _, err := ssh.ParseAuthorizedKey([]byte(cfg.SSHHostPublicKey))
		if err != nil || !bytes.Equal(public.Marshal(), signer.PublicKey().Marshal()) {
			return errors.New("SSH gateway public and private host keys differ")
		}
		listener, err := net.Listen("tcp", *sshAddress)
		if err != nil {
			return errors.New("listen SSH gateway")
		}
		sshGateway := &workspaceaccess.SSHGateway{Service: service, HostKey: signer}
		go func() { errorsCh <- sshGateway.Serve(ctx, listener) }()
	}
	go func() { errorsCh <- server.ListenAndServe() }()
	select {
	case <-ctx.Done():
	case err := <-errorsCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return errors.New("serve Workspace gateway")
		}
		return nil
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return server.Shutdown(shutdown)
}
