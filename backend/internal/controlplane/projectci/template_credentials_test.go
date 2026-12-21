package projectci

import (
	"strings"
	"testing"
)

func TestRunRejectsEmptyCredentialSelectors(t *testing.T) {
	d := WorkflowDefinition{Manifest: `spec:
  arguments:
    parameters:
    - {name: git-credentials-secret-name, value: ""}
    - {name: registry-credentials-secret-name, value: ""}
  templates:
  - name: check-image-exists
    inputs:
      artifacts:
      - git:
          usernameSecret: {name: "{{workflow.parameters.git-credentials-secret-name}}", key: username}
      parameters:
      - {name: registry-secret, value: "{{workflow.parameters.registry-credentials-secret-name}}"}
    container:
      env:
      - valueFrom:
          secretKeyRef: {name: "{{inputs.parameters.registry-secret}}", key: password}
`}
	c := Config{Environment: map[string]string{"build-script-relative-path": "container/build.sh"}}
	err := d.Bind(&c, nil, true)
	if err == nil || !strings.Contains(err.Error(), GitSecretParam) || !strings.Contains(err.Error(), RegistrySecretParam) {
		t.Fatalf("expected both missing credentials, got %v", err)
	}
	c.Environment[GitSecretParam] = "git-access"
	c.Environment[RegistrySecretParam] = "registry-access"
	if err := d.Bind(&c, nil, true); err != nil {
		t.Fatal(err)
	}
	// An unspecified project credential must preserve the template default.
	c.Environment[RegistrySecretParam] = ""
	d.Manifest = strings.Replace(d.Manifest, `name: registry-credentials-secret-name, value: ""`, `name: registry-credentials-secret-name, value: "template-registry"`, 1)
	if err := d.Bind(&c, nil, true); err != nil {
		t.Fatal(err)
	}
}
