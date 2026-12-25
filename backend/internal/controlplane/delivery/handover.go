package delivery

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/credential"
)

type ExternalImage struct {
	Image           string `json:"image"`
	RegistryKey     string `json:"registry_key"`
	RegistryVersion int    `json:"registry_version"`
}

type Handover struct {
	ID          uuid.UUID       `json:"id" gorm:"primaryKey"`
	PlanHash    string          `json:"plan_hash"`
	Images      []ExternalImage `json:"images" gorm:"serializer:json"`
	RequestedBy uuid.UUID       `json:"requested_by"`
	RequestedAt time.Time       `json:"requested_at"`
	ExpiresAt   time.Time       `json:"expires_at"`
	ApprovedBy  *uuid.UUID      `json:"approved_by,omitempty"`
	ApprovedAt  *time.Time      `json:"approved_at,omitempty"`
}

type HandoverRequest struct {
	Confirm  bool   `json:"confirm"`
	PlanHash string `json:"plan_hash,omitempty"`
}

func (r HandoverRequest) Valid(approve bool) bool {
	return r.Confirm && ((!approve && r.PlanHash == "") || (approve && discoveryHash.MatchString(r.PlanHash)))
}

// The original operator must release this specific import, not merely allow
// discovery. Never interpret a missing manager or a controller as manual.
func InspectHandover(ctx context.Context, vault *credential.Vault, connect TargetConnection, target credential.DeploymentTarget, actor DiscoveryActor, version int, item DiscoveryImport) (credential.Envelope, error) {
	var backup credential.Envelope
	p, err := discover(ctx, vault, connect, target, actor, version, func(o discoveryObject, d DiscoveredDeployment) error {
		if d.Name != item.Name {
			return nil
		}
		m := o.Metadata
		var owners []json.RawMessage
		if d.UID != item.UID || item.Manager != "manual" || d.Manager != "manual" ||
			m.Labels["rock.dev/team-id"] != actor.TeamID.String() || m.Annotations["rock.dev/handover"] != item.ID.String() ||
			len(m.OwnerReferences) > 0 && (json.Unmarshal(m.OwnerReferences, &owners) != nil || len(owners) != 0) ||
			d.ConfigDigest != item.ConfigDigest || !slices.Equal(d.Images, item.Images) {
			return ErrConflict
		}
		// Only the desired state, never status, managed fields or target credentials.
		data, err := json.Marshal(map[string]any{
			"apiVersion": "apps/v1", "kind": "Deployment", "spec": o.Spec,
			"metadata": map[string]any{"name": d.Name, "namespace": m.Namespace, "labels": m.Labels, "annotations": m.Annotations},
		})
		if err != nil {
			return err
		}
		defer clear(data)
		backup = vault.SealDiscoveryBackup(item.TeamID, item.ID, item.UID, data)
		return nil
	})
	if err != nil {
		return credential.Envelope{}, err
	}
	if p.DiscoverySource != item.DiscoverySource || len(backup.Ciphertext) == 0 {
		return credential.Envelope{}, ErrConflict
	}
	return backup, nil
}
