package application

import (
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

var (
	ErrInvalid    = errors.New("invalid application or component")
	ErrDependency = errors.New("invalid or cyclic component dependency")
	ErrSource     = errors.New("invalid component source")
	ErrConflict   = errors.New("application changed or archived")
	ErrNotFound   = errors.New("application not found")
	keyPattern    = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

type Page struct {
	Items []Application `json:"items"`
	Next  string        `json:"next_cursor,omitempty"`
}

type Application struct {
	ID         uuid.UUID   `json:"id"`
	TeamID     uuid.UUID   `json:"team_id"`
	Slug       string      `json:"slug"`
	Name       string      `json:"name"`
	Version    int         `json:"version"`
	Archived   bool        `json:"archived"`
	Components []Component `json:"components"`
	CreatedAt  time.Time   `json:"created_at"`
}

type Component struct {
	ID        uuid.UUID   `json:"id"`
	Key       string      `json:"key"`
	ProjectID uuid.UUID   `json:"project_id"`
	Template  Template    `json:"template"`
	DependsOn []uuid.UUID `json:"depends_on"`
}

// Stateless workload template. The image comes only from a release origin.
type Template struct {
	Version int `json:"version"`
	Port    int `json:"port"`
}

// Ordered returns a deterministic dependency-first copy, without modifying the caller's draft.
func (a Application) Ordered() ([]Component, error) {
	if a.ID == uuid.Nil || a.TeamID == uuid.Nil || !keyPattern.MatchString(a.Slug) || strings.TrimSpace(a.Name) == "" || utf8.RuneCountInString(a.Name) > 128 || a.Version < 1 || len(a.Components) == 0 {
		return nil, ErrInvalid
	}
	byID := make(map[uuid.UUID]Component, len(a.Components))
	keys := map[string]bool{}
	components := append([]Component(nil), a.Components...)
	for _, c := range components {
		if c.ID == uuid.Nil || byID[c.ID].ID != uuid.Nil || !keyPattern.MatchString(c.Key) || keys[c.Key] || c.ProjectID == uuid.Nil || c.Template.Version < 1 || c.Template.Port < 1 || c.Template.Port > 65535 {
			return nil, ErrInvalid
		}
		keys[c.Key] = true
		c.DependsOn = append([]uuid.UUID{}, c.DependsOn...)
		sort.Slice(c.DependsOn, func(i, j int) bool { return c.DependsOn[i].String() < c.DependsOn[j].String() })
		byID[c.ID] = c
	}
	sort.Slice(components, func(i, j int) bool { return components[i].Key < components[j].Key })
	ordered := make([]Component, 0, len(components))
	visiting, done := map[uuid.UUID]bool{}, map[uuid.UUID]bool{}
	var visit func(uuid.UUID) error
	visit = func(id uuid.UUID) error {
		if done[id] {
			return nil
		}
		c, ok := byID[id]
		if !ok || visiting[id] {
			return ErrDependency
		}
		visiting[id] = true
		for i, d := range c.DependsOn {
			if i > 0 && c.DependsOn[i-1] == d {
				return ErrDependency
			}
			if err := visit(d); err != nil {
				return err
			}
		}
		delete(visiting, id)
		done[id] = true
		ordered = append(ordered, c)
		return nil
	}
	for _, c := range components {
		if err := visit(c.ID); err != nil {
			return nil, err
		}
	}
	return ordered, nil
}
