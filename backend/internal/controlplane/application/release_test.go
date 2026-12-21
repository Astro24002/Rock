package application

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/verification"
)

func TestReleaseSelection(t *testing.T) {
	now := time.Now().UTC()
	expiry := now.Add(time.Hour)
	actor := uuid.New()
	b := Component{ID: uuid.New(), Key: "backend", ProjectID: uuid.New(), Template: Template{Version: 1, Port: 8080}}
	f := Component{ID: uuid.New(), Key: "frontend", ProjectID: uuid.New(), DependsOn: []uuid.UUID{b.ID}, Template: Template{Version: 1, Port: 80}}
	a := Application{ID: uuid.New(), TeamID: uuid.New(), Name: "Workbench", Slug: "workbench", Version: 1, Components: []Component{f, b}}
	evidence := map[uuid.UUID]verification.Record{}
	add := func(c Component, d string) Selection {
		s := Selection{ComponentID: c.ID, OriginID: uuid.New()}
		evidence[s.OriginID] = verification.Record{ID: uuid.NewString(), TeamID: a.TeamID.String(), ProjectID: c.ProjectID.String(), OriginID: s.OriginID.String(), Image: "registry.example/team/" + c.Key + "@sha256:" + strings.Repeat(d, 64), Status: "passed", ExpiresAt: &expiry}
		return s
	}
	f1, b1, b2 := add(f, "a"), add(b, "b"), add(b, "c")
	resolve := func(_, _, origin uuid.UUID) (verification.Record, error) { return evidence[origin], nil }
	r1, err := a.Freeze(nil, 0, []Selection{f1, b1}, actor, now, resolve)
	require.NoError(t, err)
	r2, err := a.Freeze(&r1, 1, []Selection{b2}, actor, now, resolve)
	require.NoError(t, err)
	require.Len(t, r2.Components, 2)
	require.NotEqual(t, r1.ContentHash, r2.ContentHash)
	changed, err := r2.Changed(r1)
	require.NoError(t, err)
	require.Equal(t, []uuid.UUID{b.ID}, changed)
	_, err = a.Freeze(&r2, 1, []Selection{b2}, actor, now, resolve)
	require.ErrorIs(t, err, ErrConflict)
	_, err = a.Freeze(nil, 0, []Selection{b1}, actor, now, resolve)
	require.ErrorIs(t, err, ErrSource)
	_, err = a.Freeze(nil, 0, []Selection{f1, b1, b2}, actor, now, resolve)
	require.ErrorIs(t, err, ErrInvalid)
	_, err = a.Freeze(&r1, 1, []Selection{b2}, actor, expiry, resolve)
	require.ErrorIs(t, err, ErrSource)
	other := a
	other.ID = uuid.New()
	other.Components = []Component{b}
	other.Components[0].ID = uuid.New()
	shared, err := other.Freeze(nil, 0, []Selection{{other.Components[0].ID, b1.OriginID}}, actor, now, resolve)
	require.NoError(t, err)
	require.Equal(t, r1.Components[0].Image, shared.Components[0].Image)
	other.TeamID = uuid.New()
	_, err = other.Freeze(nil, 0, []Selection{{other.Components[0].ID, b1.OriginID}}, actor, now, resolve)
	require.ErrorIs(t, err, ErrSource)
	a.Components[0].DependsOn[0] = uuid.New()
	a.Components[1].Template.Port = 9090
	a.Archived = true
	_, err = a.Freeze(&r2, 2, nil, actor, now, resolve)
	require.ErrorIs(t, err, ErrConflict)
	require.Equal(t, b.ID, r1.Components[1].DependsOn[0])
	require.Equal(t, 8080, r1.Components[0].Template.Port)
}
