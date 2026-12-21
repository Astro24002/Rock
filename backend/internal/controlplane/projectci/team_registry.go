package projectci

import (
	"io/fs"
	"regexp"
	"strings"
)

type TeamRegistry struct {
	Category    string `json:"category" gorm:"default:image"`
	RegistryKey string `json:"registry_key" gorm:"primaryKey;type:varchar(63)"`
	TeamID      string `json:"-" gorm:"primaryKey;type:char(36)"`
	Endpoint    string `json:"endpoint"`
	Namespace   string `json:"namespace"`
	Username    string `json:"username"`
	Version     int    `json:"version"`
}

func (r *TeamRegistry) IsImage() bool {
	return r != nil && r.Category == "image"
}

func RegistryKey(key string) string {
	if key == "" {
		return "default"
	}
	return key
}

var namespaceComponent = regexp.MustCompile(`^[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*$`)

func RegistryNamespace(teamName, teamSlug string) string {
	name := strings.ToLower(teamName)
	if namespaceComponent.MatchString(name) {
		return name
	}
	return teamSlug
}

func ApplyTeamRegistry(c *Config, registry *TeamRegistry, namespace string) {
	delete(c.Environment, "registry")
	delete(c.Environment, "registry-namespace")
	c.RegistryVersion = 0
	if !registry.IsImage() {
		return
	}
	if c.Environment == nil {
		c.Environment = map[string]string{}
	}
	c.RegistryKey = RegistryKey(registry.RegistryKey)
	c.RegistryVersion = registry.Version
	c.Environment["registry"] = strings.TrimPrefix(registry.Endpoint, "https://")
	c.Environment["registry-namespace"] = namespace
}

func ValidProjectEnvironment(values map[string]string) bool {
	for name, value := range values {
		switch name {
		case "build-script-relative-path":
			if !validScriptPath(value) {
				return false
			}
		case "extra-env-configmap-name", GitSecretParam, RegistrySecretParam:
			if value != "" && (len(value) > 253 || !configMapName.MatchString(value)) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

var configMapName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`)

func validScriptPath(value string) bool {
	return value != "." && len(value) <= 1024 && fs.ValidPath(value) &&
		!strings.ContainsAny(value, "\\\x00\r\n:") && strings.TrimSpace(value) == value
}
