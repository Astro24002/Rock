package credential

import (
	"net/url"
	"strings"

	"github.com/distribution/reference"
)

// RegistryOrigin uses the same name normalization as Docker, including Docker Hub aliases.
func RegistryOrigin(image string) (string, error) {
	named, err := reference.ParseNormalizedNamed(image)
	if err != nil {
		return "", err
	}
	u, err := url.Parse("https://" + strings.ToLower(reference.Domain(named)))
	if err != nil {
		return "", err
	}
	if strings.HasSuffix(u.Host, ":443") {
		u.Host = strings.TrimSuffix(u.Host, ":443")
	}
	return u.String(), nil
}

func MatchesRegistryImage(m Metadata, image string) bool {
	if m.Kind != Registry || m.Status != "active" {
		return false
	}
	origin, err := RegistryOrigin(image)
	endpoint := m.Endpoint
	if endpoint == "https://index.docker.io" || endpoint == "https://registry-1.docker.io" {
		endpoint = "https://docker.io"
	}
	return err == nil && origin == endpoint
}
