package credential

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
)

type DeliveryEnvironment struct {
	ID           string     `json:"id"`
	TeamID       string     `json:"-" gorm:"uniqueIndex:uk_env_active_type;uniqueIndex:uk_env_active_name"`
	Name         string     `json:"name" gorm:"uniqueIndex:uk_env_active_name"`
	TypeID       *uuid.UUID `json:"type_id,omitempty" gorm:"uniqueIndex:uk_env_active_type"`
	ActiveMarker *int       `json:"-" gorm:"uniqueIndex:uk_env_active_type;uniqueIndex:uk_env_active_name"`
	Status       string     `json:"status" gorm:"default:legacy"`
	Note         string     `json:"note"`
	Version      int        `json:"version" gorm:"default:1"`
	DeletedAt    *time.Time `json:"deleted_at,omitempty"`
	Protection   string     `json:"protection" gorm:"default:unknown"`
	AccessLevel  string     `json:"access_level" gorm:"default:normal"`
}

func (e DeliveryEnvironment) EffectiveAccess() string {
	if e.Protection == "production" {
		return "approval"
	}
	return e.AccessLevel
}

func (e DeliveryEnvironment) AllowDirect() bool {
	return e.available() && (e.AccessLevel == "normal" || e.AccessLevel == "protected") &&
		(e.Protection == "development" || e.Protection == "test" || e.Protection == "staging")
}

func (e DeliveryEnvironment) available() bool {
	return e.DeletedAt == nil && (e.Status == "" || e.Status == "legacy" || e.Status == "active")
}

func (e DeliveryEnvironment) ApprovalStaging() bool {
	return e.available() && e.Protection == "staging" && e.AccessLevel == "approval"
}

func NamespaceUID(ctx context.Context, c KubeConfig, token []byte, namespace string) (uuid.UUID, error) {
	client, err := c.Client()
	if err != nil || !kubeNamespace.MatchString(namespace) || len(token) == 0 {
		return uuid.Nil, ErrClusterUnavailable
	}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.Endpoint, "/")+"/api/v1/namespaces/"+namespace, nil)
	if err != nil {
		return uuid.Nil, ErrClusterUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+string(token))
	resp, err := client.Do(req)
	if err != nil {
		return uuid.Nil, ErrClusterUnavailable
	}
	defer resp.Body.Close()
	var ns struct {
		Metadata struct {
			Name              string
			UID               uuid.UUID
			DeletionTimestamp *string
		}
		Status struct{ Phase string }
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&ns) != nil || ns.Metadata.Name != namespace || ns.Metadata.UID == uuid.Nil || ns.Metadata.DeletionTimestamp != nil || ns.Status.Phase != "Active" {
		return uuid.Nil, ErrClusterUnavailable
	}
	return ns.Metadata.UID, nil
}

func (DeliveryEnvironment) TableName() string { return "team_delivery_environments" }

type DeploymentTarget struct {
	ID            string `json:"id"`
	TeamID        string `json:"-"`
	Name          string `json:"name"`
	EnvironmentID string `json:"environment_id"`
	Kind          string `json:"kind"`
	KubeConfig    `gorm:"embedded"`
	KeyID         string `json:"-"`
	Ciphertext    []byte `json:"-"`
}

func (DeploymentTarget) TableName() string { return "team_deployment_targets" }

func (t DeploymentTarget) binding() []byte {
	data, _ := json.Marshal([]string{"rock.team-k8s.v1", t.TeamID, t.ID, t.Endpoint, t.CAPEM})
	return data
}
func (v *Vault) SealTarget(t *DeploymentTarget, token string) error {
	if v == nil {
		return ErrUnavailable
	}
	if !ValidSecret(token) {
		return ErrDeploymentInput
	}
	t.KeyID = v.active
	t.Ciphertext = v.keys[v.active].Seal(nil, nil, []byte(token), t.binding())
	return nil
}
func (v *Vault) TargetToken(t DeploymentTarget) ([]byte, error) {
	if v == nil || v.keys[t.KeyID] == nil {
		return nil, ErrUnavailable
	}
	return v.keys[t.KeyID].Open(nil, nil, t.Ciphertext, t.binding())
}

var ErrDeploymentInput = errors.New("请检查环境、连接信息及 Token；修改 API 地址或 CA 时需重新输入 Token")
var ErrDeploymentConflict = errors.New("名称重复、配置已更新或环境仍绑定部署项")

func (t DeploymentTarget) Valid() bool {
	if strings.TrimSpace(t.Name) == "" || len([]rune(t.Name)) > 80 {
		return false
	}
	if _, err := uuid.Parse(t.EnvironmentID); err != nil {
		return false
	}
	if t.Kind == "compose" {
		return t.Endpoint == "" && t.Namespace == "" && t.CAPEM == ""
	}
	if t.Kind != "kubernetes" {
		return false
	}
	client, err := t.Client()
	if err != nil {
		return false
	}
	client.CloseIdleConnections()
	return true
}

func CheckKubeConnection(ctx context.Context, c KubeConfig, token []byte) error {
	client, err := c.Client()
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	body, _ := json.Marshal(map[string]any{"apiVersion": "authorization.k8s.io/v1", "kind": "SelfSubjectAccessReview", "spec": map[string]any{"resourceAttributes": map[string]string{"namespace": c.Namespace, "verb": "create", "resource": "secrets"}}})
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(c.Endpoint, "/")+"/apis/authorization.k8s.io/v1/selfsubjectaccessreviews", strings.NewReader(string(body)))
	if err != nil {
		return ErrClusterUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+string(token))
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return ErrClusterUnavailable
	}
	defer res.Body.Close()
	var review struct{ Status struct{ Allowed bool } }
	if res.StatusCode/100 != 2 || json.NewDecoder(res.Body).Decode(&review) != nil || !review.Status.Allowed {
		return ErrClusterUnavailable
	}
	return nil
}
