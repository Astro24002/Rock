package devenvironment

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVersionConfigurationRejectsMutableAndAmbiguousRuntimeInputs(t *testing.T) {
	valid := Configuration{ImageReference: "registry.example.com/rock/ide@sha256:" + strings.Repeat("a", 64)}
	require.NoError(t, valid.Normalize())
	for name, mutate := range map[string]func(*Configuration){
		"mutable tag":       func(c *Configuration) { c.ImageReference = "registry.example.com/rock/ide:latest" },
		"short digest":      func(c *Configuration) { c.ImageReference = "registry.example.com/rock/ide@sha256:abc" },
		"image URL":         func(c *Configuration) { c.ImageReference = "https://" + c.ImageReference },
		"port collision":    func(c *Configuration) { c.SSHPort = c.IDEPort },
		"invalid port":      func(c *Configuration) { c.IDEPort = 65536 },
		"IDE URL":           func(c *Configuration) { c.IDEPath = "https://example.com/ide" },
		"encoded traversal": func(c *Configuration) { c.IDEPath = "/%2e%2e/admin" },
		"network path":      func(c *Configuration) { c.IDEPath = "//example.com/ide" },
		"query string":      func(c *Configuration) { c.HealthcheckPath = "/health?token=secret" },
		"empty query":       func(c *Configuration) { c.HealthcheckPath = "/health?" },
		"empty executable":  func(c *Configuration) { c.StartupCommand = []string{"", "arg"} },
		"null argument":     func(c *Configuration) { c.StartupCommand = []string{"/start", "arg\x00"} },
		"unknown tool":      func(c *Configuration) { c.AITools = []string{"unknown"} },
	} {
		t.Run(name, func(t *testing.T) { value := valid; mutate(&value); require.Error(t, value.Normalize()) })
	}
}
