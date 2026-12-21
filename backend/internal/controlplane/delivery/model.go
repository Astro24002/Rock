package delivery

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

var (
	ErrReplicaManaged  = errors.New("replicas controlled externally")
	ErrRecoveryBlocked = errors.New("recovery not permitted")
	ErrProtected       = errors.New("environment is protected")
	ErrConflict        = errors.New("binding conflict")
	ErrInvalid         = errors.New("invalid binding settings")
)

type Binding struct {
	ID            uuid.UUID `gorm:"primaryKey" json:"id"`
	TeamID        uuid.UUID `gorm:"uniqueIndex:uk_binding" json:"team_id"`
	ApplicationID uuid.UUID `gorm:"uniqueIndex:uk_binding" json:"application_id"`
	EnvironmentID uuid.UUID `gorm:"uniqueIndex:uk_binding" json:"environment_id"`
	TargetID      uuid.UUID `json:"target_id"`
	ClusterUID    uuid.UUID `json:"cluster_uid"`
	NamespaceUID  uuid.UUID `json:"namespace_uid"`
	Namespace     string    `json:"namespace"`
	Mode          string    `json:"mode"`
	Version       int       `json:"version"`
	Generation    int64     `json:"generation"`
}

func (Binding) TableName() string { return "application_bindings" }

type Resources struct {
	Replicas int `json:"replicas"`
	CPUMilli int `json:"cpu_milli" gorm:"column:cpu_milli"`
	MemoryMi int `json:"memory_mi"`
}

func (r Resources) Valid() bool {
	return r.Replicas > 0 && r.Replicas <= 100 && r.CPUMilli >= 10 && r.CPUMilli <= 64000 && r.MemoryMi >= 16 && r.MemoryMi <= 262144
}

type Config struct {
	TeamID        uuid.UUID `gorm:"primaryKey" json:"team_id"`
	BindingID     uuid.UUID `gorm:"primaryKey" json:"binding_id"`
	Version       int       `gorm:"primaryKey;autoIncrement:false" json:"version"`
	OperationID   uuid.UUID `json:"operation_id"`
	TargetVersion int       `json:"target_version"`
	AppVersion    int       `json:"application_version"`
	Resources     `gorm:"embedded"`
	ContentHash   string    `json:"content_hash"`
	CreatedAt     time.Time `json:"created_at"`
}

func (Config) TableName() string { return "environment_config_versions" }

type Claim struct {
	ClusterUID                     uuid.UUID `gorm:"primaryKey"`
	Namespace                      string    `gorm:"primaryKey"`
	Kind                           string    `gorm:"primaryKey"`
	Name                           string    `gorm:"primaryKey"`
	TeamID, BindingID, ComponentID uuid.UUID
	HandoverID                     *uuid.UUID
}

func (Claim) TableName() string { return "binding_claims" }

type Setup struct {
	ApplicationID   uuid.UUID `json:"application_id"`
	EnvironmentID   uuid.UUID `json:"environment_id"`
	TargetID        uuid.UUID `json:"target_id"`
	TargetVersion   int       `json:"target_version"`
	AppVersion      int       `json:"application_version"`
	ExpectedVersion int       `json:"expected_version"`
	Resources
}

type Identity struct {
	ClusterUID, NamespaceUID uuid.UUID
	Namespace                string
}

type View struct {
	Binding
	Environment string `json:"environment"`
	Target      string `json:"target"`
	Protection  string `json:"protection"`
	AccessLevel string `json:"access_level"`
	Config      Config `json:"config"`
}

func Hash(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(data))
}
