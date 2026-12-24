package credential

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type Keyring struct {
	ActiveKeyID    string            `json:"active_key_id"`
	Keys           map[string][]byte `json:"keys"`
	IdempotencyKey []byte            `json:"idempotency_key"`
}
type Vault struct {
	active        string
	keys          map[string]cipher.AEAD
	commitmentKey []byte
}
type Envelope struct {
	KeyID      string `json:"-"`
	Ciphertext []byte `json:"-"`
}

// Resource snapshots can include environment variables and ConfigMap values.
func (v *Vault) SealSnapshot(binding string, data []byte) (Envelope, error) {
	if v == nil || binding == "" || len(data) == 0 {
		return Envelope{}, ErrUnavailable
	}
	aad := []byte("rock.resource-history.v1\x00" + binding)
	return Envelope{KeyID: v.active, Ciphertext: v.keys[v.active].Seal(nil, nil, data, aad)}, nil
}

func (v *Vault) OpenSnapshot(binding string, stored Envelope) ([]byte, error) {
	if v == nil || binding == "" || v.keys[stored.KeyID] == nil {
		return nil, ErrUnavailable
	}
	return v.keys[stored.KeyID].Open(nil, nil, stored.Ciphertext, []byte("rock.resource-history.v1\x00"+binding))
}

func NewVault(ring Keyring) (*Vault, error) {
	if len(ring.Keys) == 0 || len(ring.Keys) > 16 || len(ring.IdempotencyKey) != 32 || ring.Keys[ring.ActiveKeyID] == nil {
		return nil, errors.New("invalid credential keyring")
	}
	v := &Vault{active: ring.ActiveKeyID, keys: make(map[string]cipher.AEAD), commitmentKey: append([]byte(nil), ring.IdempotencyKey...)}
	for id, key := range ring.Keys {
		if !regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`).MatchString(id) || len(key) != 32 || hmac.Equal(key, ring.IdempotencyKey) {
			return nil, errors.New("invalid credential keyring")
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, errors.New("invalid credential keyring")
		}
		aead, err := cipher.NewGCMWithRandomNonce(block)
		if err != nil {
			return nil, errors.New("invalid credential keyring")
		}
		v.keys[id] = aead
	}
	return v, nil
}

func LoadVault(path string) (*Vault, error) {
	if path == "" {
		return nil, nil
	}
	if !filepath.IsAbs(path) {
		return nil, errors.New("credential keyring path must be absolute")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("read credential keyring")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0037 != 0 || info.Size() > 16384 {
		return nil, errors.New("credential keyring requires a regular file with mode 0600 or 0640")
	}
	decoder := json.NewDecoder(io.LimitReader(f, 16385))
	decoder.DisallowUnknownFields()
	var ring Keyring
	if decoder.Decode(&ring) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return nil, errors.New("invalid credential keyring")
	}
	return NewVault(ring)
}

// Mutable lifecycle fields are excluded; ciphertext is bound to its immutable owner and target.
func associatedData(m Metadata) []byte {
	value := struct {
		Domain             string
		ID, Team, Owner    string
		Name               string
		Kind               Kind
		Endpoint, Username string
	}{"rock.credential.v1", m.ID.String(), m.TeamID.String(), m.OwnerUserID.String(), m.Name, m.Kind, m.Endpoint, m.Username}
	data, _ := json.Marshal(value)
	if m.Ownership == "team" {
		return append([]byte("rock.credential.team.v1\x00"), data...)
	}
	return data
}
func (v *Vault) Seal(m Metadata, secret string) (Envelope, error) {
	if v == nil {
		return Envelope{}, ErrUnavailable
	}
	if m.Validate() != nil || m.Status != "active" || !ValidSecret(secret) {
		return Envelope{}, errors.New("invalid credential")
	}
	return Envelope{KeyID: v.active, Ciphertext: v.keys[v.active].Seal(nil, nil, []byte(secret), associatedData(m))}, nil
}
func (v *Vault) Open(m Metadata, stored Envelope) ([]byte, error) {
	if v == nil {
		return nil, ErrUnavailable
	}
	if m.Validate() != nil || m.Status != "active" {
		return nil, ErrNotFound
	}
	aead, ok := v.keys[stored.KeyID]
	if !ok {
		return nil, errors.New("credential decryption failed")
	}
	value, err := aead.Open(nil, nil, stored.Ciphertext, associatedData(m))
	if err != nil {
		return nil, errors.New("credential decryption failed")
	}
	return value, nil
}

// Deployment keys have a separate encryption domain and are never exposed by HTTP.
func (v *Vault) SealDeploymentKey(id uuid.UUID, public string, seed []byte) (Envelope, error) {
	if v == nil {
		return Envelope{}, ErrUnavailable
	}
	if !validDeploymentSeed(id, public, seed) {
		return Envelope{}, errors.New("invalid deployment key")
	}
	aad := []byte("rock.deployment-key.v1\x00" + id.String() + "\x00" + public)
	return Envelope{KeyID: v.active, Ciphertext: v.keys[v.active].Seal(nil, nil, seed, aad)}, nil
}

func (v *Vault) OpenDeploymentKey(id uuid.UUID, public string, stored Envelope) ([]byte, error) {
	if v == nil {
		return nil, ErrUnavailable
	}
	aead, ok := v.keys[stored.KeyID]
	if !ok {
		return nil, errors.New("deployment key decryption failed")
	}
	aad := []byte("rock.deployment-key.v1\x00" + id.String() + "\x00" + public)
	seed, err := aead.Open(nil, nil, stored.Ciphertext, aad)
	if err != nil || !validDeploymentSeed(id, public, seed) {
		clear(seed)
		return nil, errors.New("deployment key decryption failed")
	}
	return seed, nil
}

func (v *Vault) SealSystemArgo(endpoint, token string) (Envelope, error) {
	if v == nil {
		return Envelope{}, ErrUnavailable
	}
	if endpoint == "" || !ValidSecret(token) {
		return Envelope{}, errors.New("invalid Argo credential")
	}
	return Envelope{KeyID: v.active, Ciphertext: v.keys[v.active].Seal(nil, nil, []byte(token), []byte("rock.system-argo.v1\x00"+endpoint))}, nil
}

func (v *Vault) OpenSystemArgo(endpoint string, stored Envelope) ([]byte, error) {
	if v == nil {
		return nil, ErrUnavailable
	}
	aead, ok := v.keys[stored.KeyID]
	if !ok {
		return nil, errors.New("Argo credential decryption failed")
	}
	token, err := aead.Open(nil, nil, stored.Ciphertext, []byte("rock.system-argo.v1\x00"+endpoint))
	if err != nil {
		return nil, errors.New("Argo credential decryption failed")
	}
	return token, nil
}

func validDeploymentSeed(id uuid.UUID, public string, seed []byte) bool {
	if id == uuid.Nil || len(seed) != ed25519.SeedSize {
		return false
	}
	private := ed25519.NewKeyFromSeed(seed)
	defer clear(private)
	key, err := ssh.NewPublicKey(private.Public())
	return err == nil && public == strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
}

func (v *Vault) SealRegistryPassword(binding string, password string) (Envelope, error) {
	if v == nil {
		return Envelope{}, ErrUnavailable
	}
	if !ValidSecret(password) {
		return Envelope{}, errors.New("invalid registry password")
	}
	return Envelope{KeyID: v.active, Ciphertext: v.keys[v.active].Seal(nil, nil, []byte(password), []byte("rock.registry.v1\x00"+binding))}, nil
}
func (v *Vault) OpenRegistryPassword(binding string, stored Envelope) ([]byte, error) {
	if v == nil {
		return nil, ErrUnavailable
	}
	key, ok := v.keys[stored.KeyID]
	if !ok {
		return nil, ErrUnavailable
	}
	return key.Open(nil, nil, stored.Ciphertext, []byte("rock.registry.v1\x00"+binding))
}

// The stable independent key preserves command identity across encryption key rotation.
func (v *Vault) Commitment(context []byte, secret string) (string, error) {
	if v == nil {
		return "", ErrUnavailable
	}
	if !ValidSecret(secret) {
		return "", errors.New("invalid credential secret")
	}
	mac := hmac.New(sha256.New, v.commitmentKey)
	_, _ = mac.Write([]byte("rock.credential.command.v1\x00"))
	_, _ = mac.Write(context)
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(secret))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}
