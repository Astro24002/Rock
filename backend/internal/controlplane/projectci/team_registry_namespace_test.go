package projectci

import "testing"

func TestRegistryNamespaceUsesTeamName(t *testing.T) {
	if got := RegistryNamespace("ADCP", "engineering"); got != "adcp" {
		t.Fatalf("expected adcp, got %q", got)
	}
}
