package command

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTeamLifecycleCreatePayload(t *testing.T) {
	create := CreateTeam{Slug: " A-9 ", Name: " Team ", Note: "  "}
	payload, err := CanonicalPayload(create)
	require.NoError(t, err)
	require.Equal(t, `{"type":"team.create","payload":{"slug":"a-9","name":"Team"}}`, string(payload))
	create.Note = "private note"
	withNote, err := CanonicalPayload(create)
	require.NoError(t, err)
	require.NotEqual(t, payload, withNote)
	require.NotContains(t, string(withNote), create.Note)
	create.Note = strings.Repeat("注", 501)
	require.Error(t, create.Normalize())
}

func TestTeamCreationDefaultsAndLimits(t *testing.T) {
	for _, tc := range []struct{ name, slug, want string }{
		{"Team-9", "", "team-9"},
		{strings.Repeat("A", 16), "", strings.Repeat("a", 16)},
		{strings.Repeat("A", 17), "", ""},
		{strings.Repeat("A", 17), "custom", "custom"},
		{"研发-1", "", ""},
		{strings.Repeat("组", 32), "dev", "dev"},
		{strings.Repeat("组", 33), "dev", ""},
		{"Bad Team", "dev", ""},
		{"Bad.Team", "dev", ""},
		{"Bad_Team", "dev", ""},
		{"Team", strings.Repeat("a", 17), ""},
		{"Team", "组", ""},
		{"Team", "-dev", ""},
	} {
		create := CreateTeam{Name: tc.name, Slug: tc.slug}
		err := create.Normalize()
		if tc.want == "" {
			require.Error(t, err, "%+v", tc)
		} else {
			require.NoError(t, err)
			require.Equal(t, tc.want, create.Slug)
		}
	}
}
