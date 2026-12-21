package deploymentkey

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"
)

type Key struct {
	ID          uuid.UUID  `json:"id"`
	Name        string     `json:"name"`
	PublicKey   string     `json:"public_key"`
	Fingerprint string     `json:"fingerprint"`
	Status      string     `json:"status"`
	CreatedAt   time.Time  `json:"created_at"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
}

func Generate(id uuid.UUID, name string, now time.Time) (Key, []byte, error) {
	name = strings.TrimSpace(name)
	if id == uuid.Nil || name == "" || len(name) > 100 || now.IsZero() {
		return Key{}, nil, errors.New("invalid deployment key identity")
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return Key{}, nil, err
	}
	defer clear(private)
	parsed, err := ssh.NewPublicKey(public)
	if err != nil {
		return Key{}, nil, err
	}
	return Key{ID: id, Name: name, PublicKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(parsed))), Fingerprint: ssh.FingerprintSHA256(parsed), Status: "active", CreatedAt: now.UTC()}, private.Seed(), nil
}
