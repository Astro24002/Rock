package command_test

import (
	"github.com/google/uuid"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/team"
	"testing"
	"time"
)

func TestCommandCreateTeamNormalizesAndValidates(t *testing.T) {
	create := command.CreateTeam{Slug: "  Platform-Team ", Name: "Platform Team"}
	if err := create.Normalize(); err != nil {
		t.Fatal(err)
	}
	if create.Slug != "platform-team" {
		t.Fatalf("slug = %q", create.Slug)
	}
	for _, slug := range []string{"", "bad slug", "-bad", "bad-", "a_very_bad_slug"} {
		if err := (command.CreateTeam{Slug: slug, Name: "Team"}).Validate(); err == nil {
			t.Errorf("slug %q accepted", slug)
		}
	}
}

func TestCommandMembershipCommandsValidate(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	grant := command.GrantMembership{TeamID: uuid.New(), UserID: uuid.New(), Role: team.RoleDeveloper, EffectiveAt: now}
	if err := grant.Validate(); err != nil {
		t.Fatal(err)
	}
	expires := now.Add(time.Hour)
	grant.ExpiresAt = &expires
	if err := grant.Validate(); err != nil {
		t.Fatal(err)
	}
	grant.Role = "owner"
	if err := grant.Validate(); err == nil {
		t.Fatal("invalid role accepted")
	}
	revoke := command.RevokeMembership{TeamID: uuid.New(), MembershipID: uuid.New(), ExpectedVersion: 1}
	if err := revoke.Validate(); err != nil {
		t.Fatal(err)
	}
	revoke.ExpectedVersion = 0
	if err := revoke.Validate(); err == nil {
		t.Fatal("non-positive version accepted")
	}
}

func TestCommandValidatedCanonicalHashIsStable(t *testing.T) {
	first := command.CreateTeam{Slug: "Platform-Team", Name: "Platform Team"}
	second := command.CreateTeam{Slug: "platform-team", Name: "Platform Team"}
	firstHash, err := command.CanonicalHash(first)
	if err != nil {
		t.Fatal(err)
	}
	secondHash, err := command.CanonicalHash(second)
	if err != nil {
		t.Fatal(err)
	}
	if firstHash != secondHash {
		t.Fatal("equivalent commands have different hashes")
	}
	if string(command.CanonicalPayload(first)) != `{"slug":"platform-team","name":"Platform Team"}` {
		t.Fatalf("unexpected canonical payload: %s", command.CanonicalPayload(first))
	}
}
