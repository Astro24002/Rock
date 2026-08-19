package command

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/team"
)

var slugPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

type CreateTeam struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

func (c *CreateTeam) Normalize() error {
	c.Slug = strings.ToLower(strings.TrimSpace(c.Slug))
	c.Name = strings.TrimSpace(c.Name)
	return c.Validate()
}
func (c CreateTeam) Validate() error {
	if !slugPattern.MatchString(strings.ToLower(strings.TrimSpace(c.Slug))) || strings.TrimSpace(c.Name) == "" {
		return errors.New("invalid create team command")
	}
	return nil
}

type GrantMembership struct {
	TeamID      uuid.UUID  `json:"team_id"`
	UserID      uuid.UUID  `json:"user_id"`
	Role        team.Role  `json:"role"`
	EffectiveAt time.Time  `json:"effective_at"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
}

func (c *GrantMembership) Normalize() error {
	if !c.EffectiveAt.IsZero() {
		c.EffectiveAt = c.EffectiveAt.UTC()
	}
	if c.ExpiresAt != nil {
		value := c.ExpiresAt.UTC()
		c.ExpiresAt = &value
	}
	return c.Validate()
}
func (c GrantMembership) Validate() error {
	if c.TeamID == uuid.Nil || c.UserID == uuid.Nil || !c.Role.Valid() || (!c.EffectiveAt.IsZero() && c.EffectiveAt.Location() != time.UTC) || (c.ExpiresAt != nil && c.ExpiresAt.Location() != time.UTC) || (c.ExpiresAt != nil && !c.EffectiveAt.IsZero() && !c.ExpiresAt.After(c.EffectiveAt)) {
		return errors.New("invalid grant membership command")
	}
	return nil
}

type RevokeMembership struct {
	TeamID          uuid.UUID `json:"team_id"`
	MembershipID    uuid.UUID `json:"membership_id"`
	ExpectedVersion int       `json:"expected_version"`
}

func (c RevokeMembership) Validate() error {
	if c.TeamID == uuid.Nil || c.MembershipID == uuid.Nil || c.ExpectedVersion <= 0 {
		return errors.New("invalid revoke membership command")
	}
	return nil
}

type canonicalCommand struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

func CanonicalPayload(value any) ([]byte, error) {
	var commandType string
	switch typed := value.(type) {
	case CreateTeam:
		if err := typed.Normalize(); err != nil {
			return nil, err
		}
		value, commandType = typed, "team.create"
	case GrantMembership:
		if err := typed.Normalize(); err != nil {
			return nil, err
		}
		value, commandType = typed, "membership.grant"
	case RevokeMembership:
		if err := typed.Validate(); err != nil {
			return nil, err
		}
		value, commandType = typed, "membership.revoke"
	default:
		return nil, errors.New("unsupported command type")
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return json.Marshal(canonicalCommand{Type: commandType, Payload: payload})
}

func Canonicalize(value any) ([]byte, error) {
	return CanonicalPayload(value)
}

func Hash(value any) ([32]byte, error) {
	payload, err := CanonicalPayload(value)
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(payload), nil
}

func CanonicalHash(value any) ([32]byte, error) {
	return Hash(value)
}
