package sshkey

import (
	"crypto/rsa"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"
)

var ErrInvalid = errors.New("invalid SSH public key")

type Key struct {
	ID          uuid.UUID  `json:"id"`
	UserID      uuid.UUID  `json:"-"`
	Name        string     `json:"name"`
	PublicKey   string     `json:"public_key"`
	Fingerprint string     `json:"fingerprint"`
	Status      string     `json:"status"`
	CreatedAt   time.Time  `json:"created_at"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
}

// Accept one plain public key, without authorized-key options or certificates.
func Normalize(raw string) (string, string, error) {
	if len(raw) > 16384 || strings.ContainsAny(strings.TrimSpace(raw), "\r\n") {
		return "", "", ErrInvalid
	}
	key, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(strings.TrimSpace(raw)))
	if err != nil || len(options) != 0 || len(strings.TrimSpace(string(rest))) != 0 {
		return "", "", ErrInvalid
	}
	switch key.Type() {
	case ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521:
	case ssh.KeyAlgoRSA:
		cryptoKey, ok := key.(ssh.CryptoPublicKey)
		if !ok {
			return "", "", ErrInvalid
		}
		public, ok := cryptoKey.CryptoPublicKey().(*rsa.PublicKey)
		if !ok || public.N.BitLen() < 3072 {
			return "", "", ErrInvalid
		}
	default:
		return "", "", ErrInvalid
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))), ssh.FingerprintSHA256(key), nil
}
