package platformartifact

import "time"

type RegistryInfo struct {
	SyncNamespaces []string   `json:"sync_namespaces,omitempty" gorm:"serializer:json"`
	Identifier     string     `json:"identifier" gorm:"-"`
	Category       string     `json:"category" gorm:"default:image;uniqueIndex:uk_platform_registry_endpoint_category"`
	Key            string     `json:"key" gorm:"column:registry_key;primaryKey"`
	Name           string     `json:"name" gorm:"column:display_name"`
	Endpoint       string     `json:"endpoint" gorm:"uniqueIndex:uk_platform_registry_endpoint_category"`
	Username       string     `json:"username,omitempty"`
	Version        int        `json:"version"`
	Health         string     `json:"health" gorm:"column:health_status"`
	HealthCode     string     `json:"health_code,omitempty"`
	CheckedAt      *time.Time `json:"checked_at,omitempty"`
	UnhealthySince *time.Time `json:"unhealthy_since,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

type NamespaceGrant struct {
	ID          string    `json:"id" gorm:"primaryKey"`
	Writable    bool      `json:"writable"`
	RegistryKey string    `json:"registry_key"`
	TeamID      string    `json:"team_id"`
	TeamName    string    `json:"team_name,omitempty" gorm:"->;-:migration"`
	Namespace   string    `json:"namespace"`
	Version     int       `json:"version"`
	CreatedAt   time.Time `json:"created_at"`
}

type CopyTask struct {
	ID                string     `json:"id"`
	TeamID            string     `json:"team_id"`
	ActorID           string     `json:"actor_id"`
	Source            string     `json:"source" gorm:"column:source_image"`
	SourceDigest      string     `json:"source_digest,omitempty"`
	PreviousDigest    string     `json:"previous_digest,omitempty"`
	Overwrite         bool       `json:"overwrite" gorm:"column:allow_overwrite"`
	RetryOf           string     `json:"retry_of,omitempty"`
	TargetRegistryKey string     `json:"target_registry_key"`
	Target            string     `json:"target" gorm:"column:target_image"`
	Status            string     `json:"status"`
	Digest            string     `json:"digest,omitempty"`
	Size              int64      `json:"size,omitempty" gorm:"column:size_bytes"`
	ErrorCode         string     `json:"error_code,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	StartedAt         *time.Time `json:"started_at,omitempty"`
	FinishedAt        *time.Time `json:"finished_at,omitempty"`
}
