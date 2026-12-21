package command

import (
	"context"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/aimodel"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/persistence"
	"testing"
	"time"
)

func TestModelsPinOwnCredentialEnvironmentAndEnforceLiveLease(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	vault := credentialTestVault(t)
	f.service.WithCredentialVault(vault)
	const secret = "model-secret-integration-canary"
	key, err := f.service.RegisterCredential(ctx, f.owner, "model-key", RegisterCredential{TeamID: f.teamID, Name: "model-key", Kind: credential.ModelAPIKey, Endpoint: "https://model.example/v1", Secret: secret})
	require.NoError(t, err)
	input := CreateModelProvider{TeamID: f.teamID, Name: "provider", Protocol: "openai_responses", AuthMode: "bearer", CredentialID: key.ID}
	_, err = f.service.CreateModelProvider(ctx, f.peer, "peer-provider", input)
	require.ErrorIs(t, err, aimodel.ErrNotFound)
	_, err = f.service.CreateModelProvider(ctx, f.admin, "admin-provider", input)
	require.ErrorIs(t, err, aimodel.ErrNotFound)
	p, err := f.service.CreateModelProvider(ctx, f.owner, "provider", input)
	require.NoError(t, err)
	again, err := f.service.CreateModelProvider(ctx, f.owner, "provider", input)
	require.NoError(t, err)
	require.Equal(t, p.ID, again.ID)
	values, err := f.repo.ListModelProviders(ctx, f.teamID, f.peer.UserID)
	require.NoError(t, err)
	require.Empty(t, values)
	env := f.environment(t)
	_, err = f.service.CreateDevelopmentEnvironmentVersion(ctx, f.owner, "model-env", environmentVersionInput(f.teamID, env.ID, "model-env", "a"))
	require.NoError(t, err)
	versions, err := f.repo.ListDevelopmentEnvironmentVersions(ctx, env.ID)
	require.NoError(t, err)
	v := versions[0]
	binput := CreateModelBinding{TeamID: f.teamID, ProviderID: p.ID, EnvironmentVersionID: v.ID, Name: "codex", Tool: "codex", ToolVersion: "0.165.0", Model: "test-model"}
	b, err := f.service.CreateModelBinding(ctx, f.owner, "binding", binput)
	require.NoError(t, err)
	require.ErrorIs(t, f.repo.RequireVerifiedModelBinding(ctx, f.teamID, b.ID, f.owner.UserID, v.ID, f.now), aimodel.ErrUnverified)
	_, err = f.service.CheckModelBinding(ctx, f.owner, "no-grant", CheckModelBinding{TeamID: f.teamID, BindingID: b.ID})
	require.ErrorIs(t, err, ErrInvalidCommand)
	cinput := CheckModelBinding{TeamID: f.teamID, BindingID: b.ID, AuthorizeCredential: true}
	check, err := f.service.CheckModelBinding(ctx, f.owner, "check", cinput)
	require.NoError(t, err)
	_, err = f.service.CheckModelBinding(ctx, f.owner, "duplicate", cinput)
	require.ErrorIs(t, err, aimodel.ErrInProgress)
	now := time.Now().UTC()
	claim, err := f.repo.ClaimModelCheck(ctx, now, time.Minute)
	require.NoError(t, err)
	require.Equal(t, check.ID, claim.CheckID)
	loader := persistence.NewModelCredentials(f.repo, vault)
	config, raw, err := loader.LoadModelCheck(ctx, claim)
	require.NoError(t, err)
	require.Equal(t, secret, string(raw))
	clear(raw)
	require.Equal(t, v.ID, config.Binding.EnvironmentVersionID)
	forged := claim
	forged.Token = uuid.New()
	_, raw, err = loader.LoadModelCheck(ctx, forged)
	require.Error(t, err)
	require.Empty(t, raw)
	require.ErrorIs(t, f.repo.FinishModelCheck(ctx, forged, aimodel.Result{}, "", now), aimodel.ErrLeaseLost)
	passed := aimodel.Result{Authentication: true, Streaming: true, ToolCall: true, ErrorHandling: true, CLIReady: true, CleanupReady: true}
	require.NoError(t, f.repo.FinishModelCheck(ctx, claim, passed, "", now))
	require.NoError(t, f.repo.RequireVerifiedModelBinding(ctx, f.teamID, b.ID, f.owner.UserID, v.ID, f.now))
	require.ErrorIs(t, f.repo.RequireVerifiedModelBinding(ctx, f.teamID, b.ID, f.owner.UserID, uuid.New(), f.now), aimodel.ErrNotFound)
	_, err = f.service.RevokeCredential(ctx, f.owner, "revoke", RevokeCredential{TeamID: f.teamID, CredentialID: key.ID})
	require.NoError(t, err)
	require.Error(t, f.repo.RequireVerifiedModelBinding(ctx, f.teamID, b.ID, f.owner.UserID, v.ID, f.now))
	_, err = f.service.CheckModelBinding(ctx, f.owner, "revoked-check", cinput)
	require.ErrorIs(t, err, aimodel.ErrNotFound)
	var data []struct{ CommandPayload []byte }
	require.NoError(t, f.db.Table("operations").Select("command_payload").Find(&data).Error)
	for _, row := range data {
		require.NotContains(t, string(row.CommandPayload), secret)
	}
}
