package account

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/mail"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"rock/internal/controlplane/authn"
	"rock/internal/controlplane/identity"
)

var (
	ErrInvalidCredentials = errors.New("invalid email or password")
	ErrInvalidSession     = errors.New("invalid browser session")
	ErrEmailExists        = errors.New("email already exists")
	ErrInvalidInput       = errors.New("invalid account input")
)

const SessionLifetime = 8 * time.Hour
const MinPasswordBytes = 6
const MaxPasswordBytes = 72

func ValidateOrigin(origin string) error {
	if origin == "" {
		return nil
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1"))) {
		return errors.New("invalid control-plane public origin")
	}
	return nil
}

type Credential struct {
	User         identity.User
	PasswordHash string
	Version      int
}

type Session struct {
	ID                uuid.UUID
	UserID            uuid.UUID
	Hash              [32]byte
	CredentialVersion int
	CreatedAt         time.Time
	ExpiresAt         time.Time
}

type Store interface {
	RegisterLoginUser(context.Context, identity.User, string) error
	FindLoginCredential(context.Context, string) (Credential, error)
	SaveBrowserSession(context.Context, Session) error
	FindBrowserSession(context.Context, [32]byte, time.Time) (Session, error)
	DeleteBrowserSession(context.Context, [32]byte) error
	ChangeLoginPassword(context.Context, uuid.UUID, int, string, time.Time) error
}

type Clock interface{ Now() time.Time }
type Service struct {
	Store Store
	Clock Clock
}

func NormalizeEmail(email string) (string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	parsed, err := mail.ParseAddress(email)
	if err != nil || parsed.Address != email || len(email) > 320 {
		return "", ErrInvalidInput
	}
	return email, nil
}

func HashPassword(password string) (string, error) {
	if !utf8.ValidString(password) || len(password) < MinPasswordBytes || len(password) > MaxPasswordBytes {
		return "", ErrInvalidInput
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(hash), err
}

func HashSession(raw string) [32]byte { return sha256.Sum256([]byte(raw)) }

func (s *Service) Register(ctx context.Context, email, displayName, password string) (identity.User, error) {
	email, err := NormalizeEmail(email)
	displayName = strings.TrimSpace(displayName)
	if err != nil || displayName == "" || len(displayName) > 200 || !utf8.ValidString(displayName) {
		return identity.User{}, ErrInvalidInput
	}
	hash, err := HashPassword(password)
	if err != nil {
		return identity.User{}, err
	}
	now, id := s.Clock.Now().UTC(), uuid.New()
	user := identity.User{ID: id, Email: email, DisplayName: displayName, ResourceUsername: identity.ResourceUsernameForID(id), Status: identity.UserStatusActive, ProfileVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := s.Store.RegisterLoginUser(ctx, user, hash); err != nil {
		return identity.User{}, err
	}
	return user, nil
}

func (s *Service) Login(ctx context.Context, email, password string) (Session, string, error) {
	normalized, err := NormalizeEmail(email)
	if err != nil || len(password) > 72 {
		return Session{}, "", ErrInvalidCredentials
	}
	credential, err := s.Store.FindLoginCredential(ctx, normalized)
	if err != nil && !errors.Is(err, ErrInvalidCredentials) {
		return Session{}, "", err
	}
	// Unknown accounts still pay the password verification cost.
	hash := credential.PasswordHash
	if hash == "" {
		hash = "$2a$10$7EqJtq98hPqEX7fNZaFWoO5NYe8qoL3HnJvWM7uMFpM.KpJm/3c1y"
	}
	valid := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
	if err != nil || !valid || !credential.User.IsActive() {
		return Session{}, "", ErrInvalidCredentials
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return Session{}, "", err
	}
	raw := base64.RawURLEncoding.EncodeToString(secret[:])
	now := s.Clock.Now().UTC()
	value := Session{ID: uuid.New(), UserID: credential.User.ID, Hash: HashSession(raw), CredentialVersion: credential.Version, CreatedAt: now, ExpiresAt: now.Add(SessionLifetime)}
	if err := s.Store.SaveBrowserSession(ctx, value); err != nil {
		return Session{}, "", err
	}
	return value, raw, nil
}

func (s *Service) Resolve(ctx context.Context, raw string) (Session, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || len(decoded) != 32 {
		return Session{}, ErrInvalidSession
	}
	return s.Store.FindBrowserSession(ctx, HashSession(raw), s.Clock.Now().UTC())
}

func (s *Service) Authenticate(ctx context.Context, raw string) (authn.Principal, error) {
	value, err := s.Resolve(ctx, raw)
	if err != nil {
		return authn.Principal{}, err
	}
	return authn.Principal{Subject: value.UserID, AuthenticatedAt: value.CreatedAt, ExpiresAt: value.ExpiresAt}, nil
}

func (s *Service) ChangePassword(ctx context.Context, user identity.User, current, next string) error {
	credential, err := s.Store.FindLoginCredential(ctx, user.Email)
	if err != nil {
		return err
	}
	if credential.User.ID != user.ID || len(current) > 72 || bcrypt.CompareHashAndPassword([]byte(credential.PasswordHash), []byte(current)) != nil {
		return ErrInvalidCredentials
	}
	hash, err := HashPassword(next)
	if err != nil {
		return err
	}
	return s.Store.ChangeLoginPassword(ctx, user.ID, credential.Version, hash, s.Clock.Now().UTC())
}
