package credential

import (
	"crypto/hmac"
	"crypto/sha256"
	"fmt"

	"github.com/google/uuid"
)

// Specs may contain low-entropy secrets. A public checksum would allow offline guesses.
func (v *Vault) DiscoveryDigest(scope string, data []byte) string {
	mac := hmac.New(sha256.New, v.commitmentKey)
	mac.Write([]byte("rock.discovery.v1\x00" + scope + "\x00"))
	mac.Write(data)
	return fmt.Sprintf("sha256:%x", mac.Sum(nil))
}

func discoveryBackupScope(team, link, uid uuid.UUID) []byte {
	return []byte("rock.discovery.backup.v1:" + team.String() + ":" + link.String() + ":" + uid.String())
}

func (v *Vault) SealDiscoveryBackup(team, link, uid uuid.UUID, data []byte) Envelope {
	return Envelope{KeyID: v.active, Ciphertext: v.keys[v.active].Seal(nil, nil, data, discoveryBackupScope(team, link, uid))}
}

func (v *Vault) OpenDiscoveryBackup(team, link, uid uuid.UUID, backup Envelope) ([]byte, error) {
	if v == nil || v.keys[backup.KeyID] == nil {
		return nil, ErrUnavailable
	}
	return v.keys[backup.KeyID].Open(nil, nil, backup.Ciphertext, discoveryBackupScope(team, link, uid))
}
