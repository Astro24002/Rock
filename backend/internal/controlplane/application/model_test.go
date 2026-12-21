package application

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestComponentGraph(t *testing.T) {
	api := Component{ID: uuid.New(), Key: "service", ProjectID: uuid.New(), Template: Template{Version: 1, Port: 8090}}
	web := Component{ID: uuid.New(), Key: "frontend", ProjectID: uuid.New(), Template: Template{Version: 1, Port: 80}, DependsOn: []uuid.UUID{api.ID}}
	a := Application{ID: uuid.New(), TeamID: uuid.New(), Slug: "portal", Name: "Portal", Version: 1, Components: []Component{web, api}}
	ordered, err := a.Ordered()
	require.NoError(t, err)
	require.Equal(t, api.ID, ordered[0].ID)
	require.Equal(t, web.ID, a.Components[0].ID)
	for _, deps := range [][]uuid.UUID{{web.ID}, {api.ID}, {uuid.New()}, {uuid.Nil}} {
		a.Components[1].DependsOn = deps
		_, err = a.Ordered()
		require.ErrorIs(t, err, ErrDependency)
	}
	a.Components[1].DependsOn = nil
	a.Components[0].DependsOn = []uuid.UUID{api.ID, api.ID}
	_, err = a.Ordered()
	require.ErrorIs(t, err, ErrDependency)
	a.Components[0] = api
	_, err = a.Ordered()
	require.ErrorIs(t, err, ErrInvalid)
}
