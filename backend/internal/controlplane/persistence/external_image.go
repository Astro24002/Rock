package persistence

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/distribution/reference"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/artifact"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/team"
)

type ExternalImage = delivery.ExternalImage

// Resolve the whole discovery snapshot before contacting any registry. At commit
// the same query runs FOR UPDATE, including the team that defines the namespace.
func externalImageClaims(db *gorm.DB, teamID uuid.UUID, images []string) ([]artifact.Claim, error) {
	if teamID == uuid.Nil || len(images) == 0 || len(images) > 32 {
		return nil, delivery.ErrInvalid
	}
	claims := make([]artifact.Claim, len(images))
	endpoints := make([]string, len(images))
	for i, image := range images {
		if len(image) > 512 {
			return nil, delivery.ErrInvalid
		}
		ref, err := reference.ParseNamed(image)
		pinned, ok := ref.(reference.Canonical)
		_, tagged := ref.(reference.Tagged)
		if err != nil || !ok || tagged || pinned.Digest().Algorithm() != "sha256" || reference.Domain(ref) == "" {
			return nil, delivery.ErrInvalid
		}
		claims[i] = artifact.Claim{TeamID: teamID, RegistryHost: reference.Domain(ref), Repository: reference.Path(ref), Digest: pinned.Digest().String()}
		endpoints[i] = "https://" + claims[i].RegistryHost
	}

	var registries []struct {
		projectci.TeamRegistry `gorm:"embedded"`
		TeamName, TeamSlug     string
	}
	err := db.Table("team_registries r").
		Select("r.team_id, r.registry_key, r.version, r.endpoint, r.namespace, r.category, t.name AS team_name, t.slug AS team_slug").
		Joins("JOIN teams t ON t.id=r.team_id AND t.status=?", team.TeamStatusActive).
		Where("r.team_id=? AND r.endpoint IN ? AND r.category='image'", teamID.String(), endpoints).
		Order("r.registry_key").Find(&registries).Error
	if err != nil {
		return nil, err
	}
	for i := range claims {
		c := &claims[i]
		for _, r := range registries {
			if !r.IsImage() || r.TeamID != teamID.String() || r.Endpoint != endpoints[i] ||
				r.Namespace != "" && !strings.HasPrefix(c.Repository, r.Namespace+"/") {
				continue
			}
			// An image supplies no registry key. Never guess between credentials.
			if c.RegistryKey != "" || !projectci.ValidTemplate(r.RegistryKey) || r.Version < 1 {
				return nil, delivery.ErrConflict
			}
			c.RegistryKey, c.RegistryVersion = r.RegistryKey, r.Version
			c.Namespace = projectci.RegistryNamespace(r.TeamName, r.TeamSlug)
		}
		if c.Namespace == "" || !strings.HasPrefix(c.Repository, c.Namespace+"/") {
			return nil, delivery.ErrConflict
		}
	}
	return claims, nil
}

func (s *ProjectCIStore) verifyExternalImages(ctx context.Context, teamID uuid.UUID, images []string) ([]ExternalImage, error) {
	return s.verifyExternalImagesWithTransport(ctx, teamID, images, nil)
}

func (s *ProjectCIStore) verifyExternalImagesWithTransport(ctx context.Context, teamID uuid.UUID, images []string, transport http.RoundTripper) ([]ExternalImage, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	claims, err := externalImageClaims(s.db.WithContext(ctx), teamID, images)
	if err != nil {
		return nil, err
	}
	checker := artifact.Controller{Store: s, Transport: transport}
	checked := make(map[string]bool)
	result := make([]ExternalImage, len(images))
	for i, c := range claims {
		if !checked[images[i]] {
			outcome := checker.Check(ctx, c)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if outcome.Availability != "available" {
				return nil, delivery.ErrConflict
			}
			checked[images[i]] = true
		}
		result[i] = ExternalImage{Image: images[i], RegistryKey: c.RegistryKey, RegistryVersion: c.RegistryVersion}
	}
	return result, nil
}

// lockExternalImages only checks trust metadata; network I/O precedes the transaction.
func lockExternalImages(tx *gorm.DB, teamID uuid.UUID, images []ExternalImage) error {
	refs := make([]string, len(images))
	for i, image := range images {
		refs[i] = image.Image
	}
	claims, err := externalImageClaims(tx.Clauses(clause.Locking{Strength: "UPDATE"}), teamID, refs)
	if err != nil {
		return err
	}
	for i, c := range claims {
		if images[i].RegistryKey != c.RegistryKey || images[i].RegistryVersion != c.RegistryVersion {
			return delivery.ErrConflict
		}
	}
	return nil
}
