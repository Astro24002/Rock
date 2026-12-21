package persistence

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/opencontainers/go-digest"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/team"
)

type handoverFixture struct {
	*discoveryFixture
	item   delivery.DiscoveryImport
	other  delivery.DiscoveryActor
	verify imageVerifier
}

func setupHandover(t *testing.T, f *discoveryFixture) handoverFixture {
	t.Helper()
	ctx := t.Context()
	tid := f.actor.TeamID
	u := seedUser(t, f.db, identity.UserStatusActive, uuid.NewString()+"@example.org")
	m := seedMembership(t, f.db, u.ID, tid.String(), team.RoleAdmin, team.MembershipStatusActive, time.Now().Add(-time.Hour), nil)
	other := delivery.DiscoveryActor{TeamID: tid, UserID: uuid.MustParse(u.ID), MembershipID: uuid.MustParse(m.ID)}
	manifest := fmt.Sprintf(`{"schemaVersion":2,"config":{"mediaType":"application/vnd.oci.image.config.v1+json","size":2,"digest":%q},"layers":[]}`, digest.FromString("{}"))
	pin := digest.FromString(manifest).String()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.RequestURI != "/v2/handover/api/manifests/"+pin {
			t.Error("unexpected registry request")
			w.WriteHeader(403)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
		w.Header().Set("Docker-Content-Digest", pin)
		fmt.Fprint(w, manifest)
	}))
	t.Cleanup(srv.Close)
	require.NoError(t, f.db.Model(&teamRow{}).Where("id=?", tid).Update("name", "Handover").Error)
	require.NoError(t, f.db.Create(&teamRegistryRow{TeamRegistry: projectci.TeamRegistry{RegistryKey: "internal", TeamID: tid.String(), Category: "image", Endpoint: srv.URL, Version: 1}}).Error)
	image := strings.TrimPrefix(srv.URL, "https://") + "/handover/api@" + pin
	f.list = fmt.Sprintf(`{"apiVersion":"apps/v1","kind":"DeploymentList","items":[{
      "metadata":{"uid":%q,"namespace":"qa","name":"api.v2","labels":{"app.kubernetes.io/managed-by":"manual","rock.dev/team-id":%q},"annotations":{}},
      "spec":{"replicas":2,"template":{"spec":{"containers":[{"image":%q,"env":[{"value":"hidden-value"}]}]}}}}]}`, f.uid, tid, image)
	p, err := f.PreviewDiscovery(ctx, f.actor, uuid.MustParse(f.target.ID))
	require.NoError(t, err)
	require.Len(t, p.Deployments, 1)
	d := p.Deployments[0]
	item, err := f.ImportDiscovery(ctx, f.actor, "import", delivery.DiscoveryRequest{ApplicationID: f.app, TargetID: p.TargetID, TargetVersion: p.TargetVersion, UID: d.UID, Name: d.Name, PreviewHash: d.PreviewHash, ReadOnly: true})
	require.NoError(t, err)
	f.change(func() {
		f.list = strings.Replace(f.list, `"annotations":{}`, `"annotations":{"rock.dev/handover":"`+item.ID.String()+`"}`, 1)
	})
	verify := func(ctx context.Context, team uuid.UUID, refs []string) ([]delivery.ExternalImage, error) {
		return f.verifyExternalImagesWithTransport(ctx, team, refs, srv.Client().Transport)
	}
	return handoverFixture{f, item, other, verify}
}

func (f handoverFixture) submit(a delivery.DiscoveryActor, key, hash string) (delivery.Handover, error) {
	return f.handover(context.Background(), a, key, f.item.ID, delivery.HandoverRequest{Confirm: true, PlanHash: hash}, f.verify)
}

func TestHandoverGuards(t *testing.T) {
	f := setupHandover(t, newDiscoveryFixture(t))
	ctx := t.Context()
	_, err := f.submit(f.admin(t, "other"), "other", "")
	require.Error(t, err)
	first, err := f.submit(f.actor, "request", "")
	require.NoError(t, err)
	_, err = f.submit(f.actor, "self", first.PlanHash)
	require.ErrorIs(t, err, delivery.ErrProtected)
	_, err = f.submit(f.other, "wrong", delivery.Hash("wrong"))
	require.ErrorIs(t, err, delivery.ErrConflict)
	require.NoError(t, f.db.Model(&handoverRecord{}).Where("id=?", first.ID).Update("expires_at", first.ExpiresAt.Add(time.Hour)).Error)
	_, err = f.submit(f.other, "extended", first.PlanHash)
	require.ErrorIs(t, err, delivery.ErrConflict)
	require.NoError(t, f.db.Model(&handoverRecord{}).Where("id=?", first.ID).Update("expires_at", first.ExpiresAt).Error)
	original := f.list
	for _, pair := range [][2]string{{f.uid.String(), uuid.NewString()}, {f.item.ID.String(), uuid.NewString()}, {`"manual"`, `"unknown"`}, {`"manual"`, `"argocd"`}, {`"labels":`, `"ownerReferences":[{}],"labels":`}, {`"replicas":2`, `"replicas":3`}, {`"annotations":{`, `"annotations":{"note":"drift",`}} {
		f.change(func() { f.list = strings.Replace(original, pair[0], pair[1], 1) })
		_, err = f.submit(f.other, "approve", first.PlanHash)
		require.ErrorIs(t, err, delivery.ErrConflict, pair)
	}
	f.change(func() { f.list = original })
	claim := delivery.Claim{ClusterUID: f.cluster, Namespace: "qa", Kind: "Deployment", Name: f.item.Name, TeamID: uuid.New(), BindingID: uuid.New(), ComponentID: uuid.New()}
	require.NoError(t, f.db.Create(&claim).Error)
	_, err = f.submit(f.other, "approve", first.PlanHash)
	require.ErrorIs(t, err, delivery.ErrConflict)
	require.NoError(t, f.db.Delete(&claim).Error)
	require.NoError(t, f.db.Model(&handoverRecord{}).Where("id=?", first.ID).Update("expires_at", time.Now().Add(-time.Minute)).Error)
	_, err = f.submit(f.other, "approve", first.PlanHash)
	require.ErrorIs(t, err, delivery.ErrConflict)
	second, err := f.submit(f.actor, "new", "")
	require.NoError(t, err)
	require.NotEqual(t, first.PlanHash, second.PlanHash)
	_, err = f.submit(f.other, "approve", first.PlanHash)
	require.ErrorIs(t, err, delivery.ErrConflict)
	var updateErr error
	f.change(func() {
		f.onList = func() {
			updateErr = f.db.Model(&membershipRow{}).Where("id=?", f.actor.MembershipID).Update("role", "developer").Error
		}
	})
	_, err = f.submit(f.other, "approve", second.PlanHash)
	f.change(func() { f.onList = nil })
	require.NoError(t, updateErr)
	require.ErrorIs(t, err, delivery.ErrProtected)
	items, err := f.ListDiscoveryImports(ctx, f.other)
	require.NoError(t, err)
	require.Nil(t, items[0].Handover.ApprovedBy)
	require.NoError(t, f.RemoveDiscoveryImport(ctx, f.other, "unlink", f.item.ID))
}

func TestHandover(t *testing.T) { exerciseHandover(t, setupHandover(t, newDiscoveryFixture(t))) }

func TestHandoverMariaDB(t *testing.T) {
	repo, v := drillDB(t)
	exerciseHandover(t, setupHandover(t, setupDiscovery(t, repo, v)))
}

func exerciseHandover(t *testing.T, f handoverFixture) {
	t.Helper()
	plan, err := f.submit(f.actor, "request", "")
	require.NoError(t, err)
	require.Len(t, plan.Images, 1)
	require.Equal(t, "internal", plan.Images[0].RegistryKey)
	require.Equal(t, f.item.Images[0], plan.Images[0].Image)
	retry, err := f.submit(f.actor, "request", "")
	require.NoError(t, err)
	require.Equal(t, plan.ID, retry.ID)
	var stored handoverRecord
	require.NoError(t, f.db.Where("id=?", plan.ID).Take(&stored).Error)
	require.NotContains(t, string(stored.Ciphertext), "hidden-value")
	data, err := f.vault.OpenDiscoveryBackup(f.actor.TeamID, f.item.ID, f.uid, stored.Envelope)
	require.NoError(t, err)
	require.Contains(t, string(data), "hidden-value")
	_, err = f.vault.OpenDiscoveryBackup(uuid.New(), f.item.ID, f.uid, stored.Envelope)
	require.Error(t, err)
	// Failure after the unique writer insert must roll the claim back as well.
	if f.db.Dialector.Name() == "mysql" {
		require.NoError(t, f.db.Exec(`CREATE TRIGGER fail_approve BEFORE UPDATE ON discovery_handovers FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='drill'`).Error)
		_, err = f.submit(f.other, "approve", plan.PlanHash)
		require.ErrorContains(t, err, "drill")
		require.NoError(t, f.db.Exec("DROP TRIGGER fail_approve").Error)
	}
	errs := make(chan error, 4)
	for range cap(errs) {
		go func() { _, err := f.submit(f.other, "approve", plan.PlanHash); errs <- err }()
	}
	for range cap(errs) {
		require.NoError(t, <-errs)
	}
	_, err = f.submit(f.other, "again", plan.PlanHash)
	require.ErrorIs(t, err, delivery.ErrConflict)
	items, err := f.ListDiscoveryImports(t.Context(), f.actor)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.NotNil(t, items[0].Handover)
	require.Equal(t, &f.other.UserID, items[0].Handover.ApprovedBy)
	b, err := json.Marshal(items)
	require.NoError(t, err)
	require.NotContains(t, string(b), "hidden-")
	var claims []delivery.Claim
	require.NoError(t, f.db.Where("cluster_uid=?", f.cluster).Find(&claims).Error)
	require.Len(t, claims, 1)
	require.Equal(t, &plan.ID, claims[0].HandoverID)
	direct := claims[0]
	direct.HandoverID, direct.BindingID, direct.ComponentID = nil, uuid.New(), uuid.New()
	if f.db.Dialector.Name() == "sqlite" {
		require.ErrorContains(t, f.db.Create(&direct).Error, "UNIQUE constraint failed")
	}
	require.ErrorIs(t, f.RemoveDiscoveryImport(t.Context(), f.actor, "unlink", f.item.ID), delivery.ErrConflict)
}
