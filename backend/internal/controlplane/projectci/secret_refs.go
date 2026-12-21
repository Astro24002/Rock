package projectci

import (
	"context"
	"errors"

	"github.com/google/uuid"
)

const GitSecretParam = "git-credentials-secret-name"
const RegistrySecretParam = "registry-credentials-secret-name"

var ErrInvalidCredentialEdit = errors.New("凭证信息无效，修改服务地址或用户名时需要重新输入密钥")

type SecretRef struct {
	TeamID string `json:"-"`
	Kind   string `json:"kind"`
	Name   string `json:"name"`
}

func (SecretRef) TableName() string { return "team_ci_secret_refs" }

func (r SecretRef) Valid() bool {
	return (r.Kind == "git" || r.Kind == "registry") && len(r.Name) <= 253 && configMapName.MatchString(r.Name)
}

type SecretRefReader interface {
	ListCISecretRefs(context.Context, uuid.UUID) ([]SecretRef, error)
}

func ValidateSecretRefs(ctx context.Context, reader SecretRefReader, team uuid.UUID, env map[string]string, mode string) error {
	// A single kind denotes a mixed configuration: only that kind uses a custom Secret.
	if mode != "" && mode != "team" && mode != "kubernetes" && mode != "git" && mode != "registry" {
		return &TemplateError{Message: "无效的凭证来源"}
	}
	if env[GitSecretParam] == "" && env[RegistrySecretParam] == "" {
		return nil
	}
	refs, err := reader.ListCISecretRefs(ctx, team)
	if err != nil {
		return err
	}
	for param, kind := range map[string]string{GitSecretParam: "git", RegistrySecretParam: "registry"} {
		if env[param] == "" {
			continue
		}
		var matchedName, matchedKind bool
		for _, ref := range refs {
			if ref.Name != env[param] {
				continue
			}
			matchedName = true
			if ref.Kind == kind {
				matchedKind = true
				break
			}
		}
		if !((SecretRef{Kind: kind, Name: env[param]}).Valid()) {
			return &TemplateError{Message: "Secret 名称格式无效：" + param}
		}
		if mode != "" && mode != "kubernetes" && mode != kind && !matchedName {
			return &TemplateError{Message: "请选择团队已登记的凭证：" + param}
		}
		if matchedName && !matchedKind {
			return &TemplateError{Message: "团队已登记的凭证用途与参数不符：" + param}
		}
	}
	return nil
}
