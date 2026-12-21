// controlplane-dev prepares an isolated local identity and development database.
// It is not part of the production API.
package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"golang.org/x/crypto/ssh"
	"io"
	"net/http"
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
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/persistence"
)

type clock struct{}

func (clock) Now() time.Time { return time.Now().UTC() }

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "control-plane development:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("expected init, seed, configure-admin, or ready")
	}
	flags := flag.NewFlagSet("controlplane-dev", flag.ContinueOnError)
	stateDir := flags.String("dir", "", "absolute development state directory")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if args[0] == "ready" {
		client := http.Client{Timeout: 3 * time.Second}
		response, err := client.Get("http://127.0.0.1:8090/readyz")
		if err != nil {
			return err
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			return fmt.Errorf("API readiness returned %d", response.StatusCode)
		}
		return nil
	}
	if !filepath.IsAbs(*stateDir) {
		return errors.New("-dir must be an absolute path")
	}
	dir := filepath.Clean(*stateDir)
	switch args[0] {
	case "init":
		return initialize(dir)
	case "seed":
		return seedDatabase(dir)
	case "configure-admin":
		return configureDevelopmentAdmin(dir)
	default:
		return errors.New("expected init, seed, configure-admin, or ready")
	}
}

func configureDevelopmentAdmin(dir string) error {
	manifest, err := readManifest(dir)
	if err != nil {
		return err
	}
	email, err := account.NormalizeEmail(manifest.User.Email)
	if err != nil || !manifest.PlatformAdmin {
		return errors.New("a valid administrator manifest is required")
	}
	password, err := os.ReadFile(filepath.Join(dir, "login-password.txt"))
	if err != nil {
		return errors.New("administrator password file is unavailable")
	}
	hash, err := account.HashPassword(strings.TrimSpace(string(password)))
	clear(password)
	if err != nil {
		return err
	}
	cfg, err := config.LoadDatabase()
	if err != nil {
		return err
	}
	db, err := gorm.Open(mysql.Open(cfg.DSN), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return errors.New("open development database")
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	manifest.User.Email = email
	if err := configureAdminAccount(ctx, db, manifest, hash, time.Now().UTC()); err != nil {
		return err
	}
	fmt.Println("Updated development administrator; existing browser sessions were revoked.")
	return nil
}

func configureAdminAccount(ctx context.Context, db *gorm.DB, manifest bootstrap.Manifest, hash string, now time.Time) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		repo := persistence.NewRepository(tx)
		if _, err := repo.FindEffectivePlatformAdmin(ctx, manifest.User.ID, now); err != nil {
			return errors.New("configured user must already be an active platform administrator")
		}
		result := tx.Table("users").Where("id = ? AND status = ?", manifest.User.ID.String(), "active").Updates(map[string]any{"email": manifest.User.Email, "display_name": manifest.User.DisplayName, "profile_version": gorm.Expr("profile_version + 1"), "updated_at": now})
		if result.Error != nil {
			return errors.New("update administrator profile; check for an existing email")
		}
		if result.RowsAffected != 1 {
			return errors.New("configured administrator is unavailable")
		}
		result = tx.Table("login_accounts").Where("user_id = ?", manifest.User.ID.String()).Updates(map[string]any{"password_hash": hash, "version": gorm.Expr("version + 1"), "updated_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			if err := repo.EnsureLoginAccount(ctx, manifest.User.ID, hash, now); err != nil {
				return err
			}
		}
		return tx.Exec("DELETE FROM browser_sessions WHERE user_id = ?", manifest.User.ID.String()).Error
	})
}

func initialize(dir string) error {
	if _, err := os.Stat(dir); err == nil {
		for _, name := range []string{"compose.env", "bootstrap.json"} {
			info, err := os.Stat(filepath.Join(dir, name))
			if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
				return fmt.Errorf("existing development state is incomplete: %s; restore it before starting", name)
			}
		}
		if _, err := readManifest(dir); err != nil {
			return err
		}
		fmt.Println("Reusing development identity and database configuration:", dir)
		if err := ensureSSHHostKey(dir); err != nil {
			return err
		}
		if err := ensureCredentialKeyring(dir); err != nil {
			return err
		}
		return ensureLoginPassword(dir)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return err
	}
	staging, err := os.MkdirTemp(filepath.Dir(dir), ".controlplane-init-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	secrets := make([]byte, 64)
	if _, err := rand.Read(secrets); err != nil {
		return err
	}
	env := fmt.Sprintf("ROCK_DEV_DB_PASSWORD=%s\nROCK_DEV_DB_ROOT_PASSWORD=%s\nROCK_DEV_HTTP_PORT=8090\n", hex.EncodeToString(secrets[:32]), hex.EncodeToString(secrets[32:]))
	manifest := bootstrap.Manifest{}
	manifest.User.ID, manifest.Team.ID = uuid.New(), uuid.New()
	manifest.User.Email, manifest.User.DisplayName, manifest.User.ResourceUsername = "developer@rock.local", "Local Developer", "developer"
	manifest.Team.Slug, manifest.Team.Name = "local-development", "Local Development"
	manifest.PlatformAdmin, manifest.GrantReference = true, "isolated-local-development"
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	for _, file := range []struct {
		name string
		data []byte
		mode os.FileMode
	}{
		{"compose.env", []byte(env), 0600}, {"bootstrap.json", append(manifestJSON, '\n'), 0644},
	} {
		if err := os.WriteFile(filepath.Join(staging, file.name), file.data, file.mode); err != nil {
			return err
		}
	}
	if err := os.Rename(staging, dir); err != nil {
		return err
	}
	if err := ensureSSHHostKey(dir); err != nil {
		return err
	}
	if err := ensureCredentialKeyring(dir); err != nil {
		return err
	}
	fmt.Println("Created development identity and database configuration:", dir)
	return ensureLoginPassword(dir)
}

func ensureLoginPassword(dir string) error {
	settings := filepath.Join(dir, "compose.env")
	data, err := os.ReadFile(settings)
	if err != nil {
		return err
	}
	if !strings.Contains(string(data), "ROCK_DEV_HOST_UID=") {
		file, err := os.OpenFile(settings, os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, writeErr := fmt.Fprintf(file, "\nROCK_DEV_HOST_UID=%d\n", os.Getuid())
		closeErr := file.Close()
		if writeErr != nil {
			return writeErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	path := filepath.Join(dir, "login-password.txt")
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var secret [16]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, writeErr := fmt.Fprintln(file, hex.EncodeToString(secret[:]))
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	fmt.Println("Initial development login password saved to", path)
	return nil
}

func provisionDevelopmentLogin(ctx context.Context, repo *persistence.Repository, id uuid.UUID, dir string) error {
	password, err := os.ReadFile(filepath.Join(dir, "login-password.txt"))
	if err != nil {
		return errors.New("development login password is missing; run controlplane-dev init first")
	}
	hash, err := account.HashPassword(strings.TrimSpace(string(password)))
	clear(password)
	if err != nil {
		return err
	}
	return repo.EnsureLoginAccount(ctx, id, hash, time.Now().UTC())
}

func ensureCredentialKeyring(dir string) error {
	path := filepath.Join(dir, "credential-keyring.json")
	settings := filepath.Join(dir, "compose.env")
	data, err := os.ReadFile(settings)
	if err != nil {
		return err
	}
	const marker = "ROCK_DEV_CREDENTIAL_KEYRING_INITIALIZED=1"
	mark := func() error {
		if strings.Contains(string(data), marker) {
			return nil
		}
		file, err := os.OpenFile(settings, os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = file.WriteString("\n" + marker + "\n")
		closeErr := file.Close()
		if err != nil {
			return err
		}
		return closeErr
	}
	if _, err := os.Stat(path); err == nil {
		_, err := credential.LoadVault(path)
		if err != nil {
			return err
		}
		return mark()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if strings.Contains(string(data), marker) {
		return errors.New("credential keyring missing; restore the original keyring instead of generating a replacement")
	}
	ring := credential.Keyring{ActiveKeyID: "local-v1", Keys: map[string][]byte{"local-v1": make([]byte, 32)}, IdempotencyKey: make([]byte, 32)}
	if _, err := rand.Read(ring.Keys["local-v1"]); err != nil {
		return err
	}
	if _, err := rand.Read(ring.IdempotencyKey); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(ring, "", "  ")
	if err != nil {
		return errors.New("encode development credential keyring")
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0640)
	if err != nil {
		return err
	}
	_, err = file.Write(append(encoded, '\n'))
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Chmod(path, 0640); err != nil {
		return err
	}
	return mark()
}

func ensureSSHHostKey(dir string) error {
	settings := filepath.Join(dir, "compose.env")
	env, err := os.ReadFile(settings)
	if err != nil {
		return err
	}
	if !strings.Contains(string(env), "ROCK_DEV_HOST_GID=") {
		file, err := os.OpenFile(settings, os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(file, "\nROCK_DEV_HOST_GID=%d\n", os.Getgid())
		closeErr := file.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	path := filepath.Join(dir, "ssh_gateway_key")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		_, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		block, err := ssh.MarshalPrivateKey(private, "Rock development SSH gateway")
		if err != nil {
			return err
		}
		data = pem.EncodeToMemory(block)
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0640)
		if err != nil {
			return err
		}
		_, err = file.Write(data)
		closeErr := file.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	} else if err != nil {
		return err
	}
	signer, err := ssh.ParsePrivateKey(data)
	if err != nil {
		return err
	}
	public := ssh.MarshalAuthorizedKey(signer.PublicKey())
	if err := os.Chmod(path, 0640); err != nil {
		return err
	}
	publicPath := path + ".pub"
	if existing, err := os.ReadFile(publicPath); err == nil && !bytes.Equal(existing, public) {
		return errors.New("SSH gateway host keys do not match")
	}
	return os.WriteFile(publicPath, public, 0644)
}

func readManifest(dir string) (bootstrap.Manifest, error) {
	var manifest bootstrap.Manifest
	file, err := os.Open(filepath.Join(dir, "bootstrap.json"))
	if err != nil {
		return manifest, err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&manifest); err != nil {
		return manifest, err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return manifest, errors.New("manifest must contain one JSON document")
	}
	if manifest.User.ID == uuid.Nil || manifest.Team.ID == uuid.Nil {
		return manifest, errors.New("manifest user and team IDs are required")
	}
	return manifest, nil
}

func seedDatabase(dir string) error {
	manifest, err := readManifest(dir)
	if err != nil {
		return err
	}
	cfg, err := config.LoadDatabase()
	if err != nil {
		return err
	}
	db, err := gorm.Open(mysql.Open(cfg.DSN), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return errors.New("open development database")
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	repo := persistence.NewRepository(db)
	_, userErr := repo.FindUser(ctx, manifest.User.ID)
	_, teamErr := repo.FindTeam(ctx, manifest.Team.ID)
	if userErr == nil && teamErr == nil {
		fmt.Println("Development user and team already exist; preserving current memberships and permissions.")
		return provisionDevelopmentLogin(ctx, repo, manifest.User.ID, dir)
	}
	if !errors.Is(userErr, identity.ErrUserNotFound) || !errors.Is(teamErr, gorm.ErrRecordNotFound) {
		return errors.New("development identity is incomplete or unavailable; refusing to overwrite existing state")
	}
	if _, err := bootstrap.NewService(repo, clock{}).Apply(ctx, manifest); err != nil {
		return err
	}
	fmt.Println("Initialized development user and team.")
	return provisionDevelopmentLogin(ctx, repo, manifest.User.ID, dir)
}
