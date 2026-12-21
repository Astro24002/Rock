package application

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/verification"
)

var ErrUnverified = errors.New("origin lacks current verification")

// Selection contains only identities. The server resolves the current evidence for every source.
type Selection struct {
	ComponentID uuid.UUID `json:"component_id"`
	OriginID    uuid.UUID `json:"origin_id"`
}

type ReleaseComponent struct {
	Component
	OriginID       uuid.UUID `json:"origin_id"`
	Image          string    `json:"image"`
	VerificationID uuid.UUID `json:"verification_id"`
}

type Release struct {
	ID                 uuid.UUID          `json:"id"`
	TeamID             uuid.UUID          `json:"team_id"`
	ApplicationID      uuid.UUID          `json:"application_id"`
	ApplicationVersion int                `json:"application_version"`
	Revision           int                `json:"revision"`
	Baseline           int                `json:"baseline"`
	ContentHash        string             `json:"content_hash"`
	Components         []ReleaseComponent `json:"components"`
	CreatedBy          uuid.UUID          `json:"created_by"`
	CreatedAt          time.Time          `json:"created_at"`
}

func (r Release) Hash() (string, error) {
	data, err := json.Marshal(r.Components)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(data)), nil
}

// Resolve must recheck the current policy, registry and membership before returning evidence.
type Resolve func(team, project, origin uuid.UUID) (verification.Record, error)

func (a Application) Freeze(previous *Release, baseline int, changes []Selection, actor uuid.UUID, now time.Time, resolve Resolve) (Release, error) {
	if a.Archived || baseline < 0 || actor == uuid.Nil || resolve == nil {
		return Release{}, ErrConflict
	}
	ordered, err := a.Ordered()
	if err != nil {
		return Release{}, err
	}
	selected := map[uuid.UUID]uuid.UUID{}
	if previous != nil {
		if previous.TeamID != a.TeamID || previous.ApplicationID != a.ID || previous.Revision != baseline || baseline == 0 {
			return Release{}, ErrConflict
		}
		for _, old := range previous.Components {
			selected[old.ID] = old.OriginID
		}
	} else if baseline != 0 {
		return Release{}, ErrConflict
	}
	changed := map[uuid.UUID]bool{}
	for _, s := range changes {
		if s.OriginID == uuid.Nil || changed[s.ComponentID] {
			return Release{}, ErrInvalid
		}
		changed[s.ComponentID] = true
		selected[s.ComponentID] = s.OriginID
	}
	r := Release{ID: uuid.New(), TeamID: a.TeamID, ApplicationID: a.ID, ApplicationVersion: a.Version, Revision: baseline + 1, Baseline: baseline, CreatedBy: actor, CreatedAt: now.UTC()}
	for _, c := range ordered {
		delete(changed, c.ID)
		origin := selected[c.ID]
		if origin == uuid.Nil {
			return Release{}, ErrSource
		}
		v, err := resolve(a.TeamID, c.ProjectID, origin)
		if err != nil {
			return Release{}, err
		}
		id, err := uuid.Parse(v.ID)
		if err != nil || id == uuid.Nil || v.TeamID != a.TeamID.String() || v.ProjectID != c.ProjectID.String() || v.OriginID != origin.String() || v.Status != "passed" || v.ExpiresAt == nil || !now.Before(*v.ExpiresAt) || !verification.Pinned(v.Image) {
			return Release{}, ErrSource
		}
		r.Components = append(r.Components, ReleaseComponent{Component: c, OriginID: origin, Image: v.Image, VerificationID: id})
	}
	if len(changed) > 0 {
		return Release{}, ErrInvalid
	}
	r.ContentHash, err = r.Hash()
	if err != nil {
		return Release{}, err
	}
	return r, nil
}

func (r Release) Changed(previous Release) ([]uuid.UUID, error) {
	if r.TeamID != previous.TeamID || r.ApplicationID != previous.ApplicationID {
		return nil, ErrConflict
	}
	old := map[uuid.UUID]ReleaseComponent{}
	for _, c := range previous.Components {
		old[c.ID] = c
	}
	ids := []uuid.UUID{}
	for _, c := range r.Components {
		if !reflect.DeepEqual(c, old[c.ID]) {
			ids = append(ids, c.ID)
		}
		delete(old, c.ID)
	}
	for id := range old {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	return ids, nil
}
