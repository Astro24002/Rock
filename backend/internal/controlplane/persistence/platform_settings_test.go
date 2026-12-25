package persistence

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/resources"
	"rock/internal/controlplane/team"
)

func settingsAdmin(t *testing.T, db *gorm.DB) uuid.UUID {
	user := seedUser(t, db, identity.UserStatusActive, "settings@example.invalid")
	seedPlatformRole(t, db, user.ID, team.PlatformRoleAdmin)
	return uuid.MustParse(user.ID)
}

func TestPlatformSettingsSecurityAndRetention(t *testing.T) {
	ctx, db := t.Context(), newTestDB(t)
	actor, r := settingsAdmin(t, db), NewRepository(db)
	policy, err := r.AccountSecurity(ctx)
	require.NoError(t, err)
	require.Equal(t, account.DefaultSecurityPolicy(), policy)
	p, err := r.RetentionSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, RetentionPolicy{90, 180}, p)
	_, err = r.UpdateRetention(ctx, actor, "invalid", 1, RetentionPolicy{0, 3651})
	require.ErrorIs(t, err, ErrInvalidSetting)
	_, err = r.UpdateRetention(ctx, uuid.New(), "denied", 1, p)
	require.ErrorIs(t, err, team.ErrPlatformRoleRequired)
	first, err := r.UpdateRetention(ctx, actor, "key", 1, p)
	require.NoError(t, err)
	replay, err := r.UpdateRetention(ctx, actor, "key", 1, p)
	require.NoError(t, err)
	require.Equal(t, first, replay)
	p.LoginDays = 20
	_, err = r.UpdateRetention(ctx, actor, "key", 1, p)
	require.ErrorIs(t, err, ErrSettingConflict)
	_, err = r.UpdateRetention(ctx, actor, "stale", 1, p)
	require.ErrorIs(t, err, ErrSettingConflict)
	_, err = r.UpdateRetention(ctx, actor, "next", 2, p)
	require.NoError(t, err)
	got, err := r.RetentionSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, p, got)
	for _, invalid := range []SecuritySettings{{25, 8, 5, 15}, {24, 7, 5, 15}, {24, 8, 6, 15}, {24, 8, 5, 14}} {
		_, err = r.UpdateSecurity(ctx, actor, "key", 1, invalid)
		require.ErrorIs(t, err, ErrInvalidSetting)
	}
	now := time.Now().UTC()
	session := browserSessionRow{ID: uuid.NewString(), UserID: actor.String(), TokenHash: make([]byte, 32), CredentialVersion: 1, CreatedAt: now, ExpiresAt: now.Add(24 * time.Hour)}
	require.NoError(t, db.Create(&session).Error)
	security := SecuritySettings{2, 15, 3, 30}
	_, err = r.UpdateSecurity(ctx, actor, "key", 1, security)
	require.NoError(t, err)
	require.NoError(t, db.Take(&session).Error)
	require.WithinDuration(t, now.Add(2*time.Hour), session.ExpiresAt, 5*time.Second)
	actual, err := r.AccountSecurity(ctx)
	require.NoError(t, err)
	require.Equal(t, account.SecurityPolicy(security), actual)
	var count int64
	require.NoError(t, db.Model(&platformAuditEvent{}).Count(&count).Error)
	require.EqualValues(t, 3, count)
	require.NoError(t, db.Model(&platformSetting{}).Where("section=?", "security").Update("payload", "{}").Error)
	_, err = r.AccountSecurity(ctx)
	require.Error(t, err)
}

func TestPlatformSettingsProjectInheritanceAndAuditRollback(t *testing.T) {
	ctx, db := t.Context(), newTestDB(t)
	actor, r := settingsAdmin(t, db), NewRepository(db)
	id := uuid.MustParse(seedTeam(t, db, "settings", team.TeamStatusActive).ID)
	g, version, err := r.GeneralSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, project.DefaultQuota(), g.ProjectDefaults)
	require.Equal(t, "Asia/Shanghai", g.Timezone)
	_, err = r.allocateProjectNumber(ctx, id, time.Now())
	require.NoError(t, err)
	g.ProjectDefaults.Daily = 0
	g.Announcement = Announcement{Text: "private-sentinel", Level: "info", Enabled: true}
	in := GeneralUpdate{GeneralPolicy: g.GeneralPolicy}
	_, err = r.UpdateGeneral(ctx, actor, "a", version, in)
	require.NoError(t, err)
	q, err := r.ProjectQuota(ctx, id)
	require.NoError(t, err)
	require.Equal(t, 0, q.Daily)
	_, err = r.allocateProjectNumber(ctx, id, time.Now())
	require.ErrorIs(t, err, project.ErrDailyLimit)
	require.NoError(t, r.SetProjectQuota(ctx, id, project.DefaultQuota()))
	_, err = r.allocateProjectNumber(ctx, id, time.Now())
	require.NoError(t, err)
	var audit platformAuditEvent
	require.NoError(t, db.Take(&audit).Error)
	require.NotContains(t, audit.SafeAfter, "private-sentinel")
	require.Contains(t, audit.SafeAfter, `"announcement_version":1`)
	require.NoError(t, db.Migrator().DropTable(&platformAuditEvent{}))
	in.Name = "unsaved"
	_, err = r.UpdateGeneral(ctx, actor, "b", 2, in)
	require.Error(t, err)
	current, v, err := r.GeneralSettings(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 2, v)
	require.Equal(t, "Rock", current.Name)
}

func TestPlatformSettingsBrandAndAnnouncement(t *testing.T) {
	ctx, db := t.Context(), newTestDB(t)
	actor, r := settingsAdmin(t, db), NewRepository(db)
	g, _, err := r.GeneralSettings(ctx)
	require.NoError(t, err)
	start := time.Now().UTC().Truncate(time.Second)
	end := start.Add(time.Hour)
	g.Announcement = Announcement{Enabled: true, Level: "info", Text: "<b>纯文本</b>", StartsAt: &start, EndsAt: &end}
	require.False(t, g.Announcement.Active(start.Add(-time.Second)))
	require.True(t, g.Announcement.Active(start))
	require.False(t, g.Announcement.Active(end))
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 257, 40))))
	buf.WriteString("discard me")
	for _, raw := range [][]byte{buf.Bytes(), []byte("<svg>"), make([]byte, 129<<10)} {
		_, err := reencodeBrand("favicon", raw)
		require.ErrorIs(t, err, ErrInvalidSetting)
	}
	webp, err := base64.StdEncoding.DecodeString("UklGRiIAAABXRUJQVlA4IBYAAAAwAQCdASoBAAEADsD+JaQAA3AAAAAA")
	require.NoError(t, err)
	img, err := reencodeBrand("favicon", webp)
	require.NoError(t, err)
	_, err = png.Decode(bytes.NewReader(img.Content))
	require.NoError(t, err)
	encoded := base64.StdEncoding.EncodeToString(buf.Bytes())
	in := GeneralUpdate{GeneralPolicy: g.GeneralPolicy, LogoPNG: &encoded}
	_, err = r.UpdateGeneral(ctx, actor, "one", 1, in)
	require.NoError(t, err)
	logo, err := r.BrandImage(ctx, "logo")
	require.NoError(t, err)
	require.NotContains(t, string(logo), "discard me")
	empty := ""
	in.LogoPNG = &empty
	_, err = r.UpdateGeneral(ctx, actor, "two", 2, in)
	require.NoError(t, err)
	_, err = r.BrandImage(ctx, "logo")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	g, _, err = r.GeneralSettings(ctx)
	require.NoError(t, err)
	require.False(t, g.Logo)
	require.EqualValues(t, 1, g.AnnouncementVersion)
}

func TestPlatformSettingsHistoryBatches(t *testing.T) {
	db := newTestDB(t)
	now := time.Now().UTC()
	expired := now.AddDate(0, 0, -10)
	for i := 0; i < 130; i++ {
		scope := strconv.Itoa(i)
		require.NoError(t, db.Create(&resourceHead{Scope: scope, RemovedAt: &expired}).Error)
		require.NoError(t, db.Create(&resources.Snapshot{Scope: scope, ObservedAt: now}).Error)
	}
	require.NoError(t, NewRepository(db).PruneHistory(t.Context(), now))
	for _, m := range []any{&resourceHead{}, &resources.Snapshot{}} {
		var count int64
		require.NoError(t, db.Model(m).Count(&count).Error)
		require.Zero(t, count)
	}
}
