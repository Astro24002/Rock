package persistence

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/credential"
	oci "rock/internal/controlplane/platformartifact"
	"rock/internal/controlplane/task"
)

var (
	ErrOCIInvalid       = errors.New("invalid OCI request")
	ErrOCIConflict      = errors.New("OCI record changed")
	ErrOCIDenied        = errors.New("OCI permission denied")
	ErrOCIRead          = errors.New("OCI list unavailable")
	platformRegistryKey = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)
)

// Keep the internal key stable: grants, tasks and encrypted credentials refer to it.
func registryInfo(info oci.RegistryInfo) oci.RegistryInfo {
	_, info.Identifier, _ = strings.Cut(info.Endpoint, "://")
	return info
}

type platformRegistry struct {
	oci.RegistryInfo               `gorm:"embedded"`
	KeyID                          string
	Ciphertext                     []byte
	UpdatedAt                      time.Time
	SyncedAt, SyncDueAt, SyncUntil *time.Time
	SyncToken, SyncError           string
}

func (platformRegistry) TableName() string { return "platform_registries" }

type platformGrant struct {
	oci.NamespaceGrant `gorm:"embedded"`
}

func (platformGrant) TableName() string { return "platform_registry_grants" }

type RegistryDirectory struct {
	Registries []oci.RegistryInfo   `json:"registries"`
	Grants     []oci.NamespaceGrant `json:"grants"`
	Copies     []oci.CopyTask       `json:"copies"`
}

func (s *ProjectCIStore) PlatformRegistryDirectory(ctx context.Context, teamID string) (RegistryDirectory, error) {
	var out RegistryDirectory
	db := s.db.WithContext(ctx)
	grants := db.Model(&platformGrant{}).Select("platform_registry_grants.*, teams.name AS team_name").Joins("JOIN teams ON teams.id=platform_registry_grants.team_id AND teams.deleted_at IS NULL")
	regs := db.Model(&platformRegistry{})
	copies := db.Model(&platformCopy{})
	if teamID != "" {
		grants = grants.Where("team_id=?", teamID)
		regs = regs.Where("registry_key IN (?)", db.Model(&platformGrant{}).Select("registry_key").Where("team_id=?", teamID)).Omit("username", "sync_namespaces")
		copies = copies.Where("team_id=?", teamID)
	}
	if err := grants.Order("registry_key,namespace,teams.name").Find(&out.Grants).Error; err != nil {
		return out, err
	}
	// Older clients use writable to populate their copy target list.
	for i := range out.Grants {
		out.Grants[i].Writable = true
	}
	if err := regs.Order("display_name,registry_key").Find(&out.Registries).Error; err != nil {
		return out, err
	}
	for i, info := range out.Registries {
		out.Registries[i] = registryInfo(info)
	}
	err := copies.Order("created_at DESC").Limit(100).Find(&out.Copies).Error
	return out, err
}

type RegistryInput struct {
	SyncNamespaces []string `json:"sync_namespaces"`
	Category       string   `json:"category"`
	Name           string   `json:"name"`
	Endpoint       string   `json:"endpoint"`
	Username       string   `json:"username"`
	Password       string   `json:"password"`
	Version        int      `json:"expected_version"`
}

func registryWriteError(err error) error {
	var dupe *mysql.MySQLError
	if postgresError(err, "23505") || errors.Is(err, gorm.ErrDuplicatedKey) || errors.As(err, &dupe) && dupe.Number == 1062 || err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return ErrOCIConflict
	}
	return err
}

func (r platformRegistry) binding() string {
	return "platform-oci\x00" + r.Key + "\x00" + r.Endpoint + "\x00" + r.Username
}

func (s *ProjectCIStore) SavePlatformRegistry(ctx context.Context, key string, in RegistryInput) (oci.RegistryInfo, error) {
	if len(in.SyncNamespaces) > 128 {
		return oci.RegistryInfo{}, ErrOCIInvalid
	}
	for i, ns := range in.SyncNamespaces {
		ns = strings.TrimSpace(ns)
		if len(ns) > 200 || strings.Contains(ns, "/") || !oci.ValidPath(ns) {
			return oci.RegistryInfo{}, ErrOCIInvalid
		}
		in.SyncNamespaces[i] = ns
	}
	slices.Sort(in.SyncNamespaces)
	in.SyncNamespaces = slices.Compact(in.SyncNamespaces)
	in.Name = strings.TrimSpace(in.Name)
	in.Username = strings.TrimSpace(in.Username)
	in.Endpoint = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(in.Endpoint)), "/")
	if in.Category == "" && in.Version == 0 {
		in.Category = "image"
	}
	if len(in.Endpoint) > 253 || in.Category != "" && in.Category != "image" && in.Category != "helm" ||
		len(in.Username) > 128 || strings.ContainsAny(in.Username, ":\r\n\x00") ||
		in.Name == "" || utf8.RuneCountInString(in.Name) > 128 || in.Version < 0 ||
		in.Password != "" && (in.Username == "" || !credential.ValidSecret(in.Password)) {
		return oci.RegistryInfo{}, ErrOCIInvalid
	}
	if (oci.Access{Endpoint: in.Endpoint, Username: in.Username}).Validate() != nil {
		return oci.RegistryInfo{}, ErrOCIInvalid
	}
	_, host, _ := strings.Cut(in.Endpoint, "://")
	if key == "" && in.Version == 0 {
		prefix := "oci"
		if in.Category == "helm" {
			prefix = "helm"
		}
		key = fmt.Sprintf("%s-%.16x", prefix, sha256.Sum256([]byte(host)))
	}
	if !platformRegistryKey.MatchString(key) {
		return oci.RegistryInfo{}, ErrOCIInvalid
	}
	var r platformRegistry
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if in.Version > 0 {
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("registry_key=?", key).Take(&r).Error; err != nil {
				return err
			}
			if r.Version != in.Version || r.Endpoint != in.Endpoint || in.Category != "" && in.Category != r.Category {
				return ErrOCIConflict
			}
		} else {
			var count int64
			r.Category = in.Category
			if err := tx.Model(&platformRegistry{}).Where("category = ? AND endpoint IN ?", in.Category, []string{"https://" + host, "http://" + host}).Count(&count).Error; err != nil {
				return err
			}
			if count != 0 {
				return ErrOCIConflict
			}
		}
		previous := r.Username
		// Omission preserves an existing selection; an explicit [] resets to all.
		scopeChanged := in.SyncNamespaces != nil && !slices.Equal(r.SyncNamespaces, in.SyncNamespaces)
		if scopeChanged {
			r.SyncNamespaces = in.SyncNamespaces
			r.SyncDueAt, r.SyncUntil, r.SyncToken, r.SyncError = nil, nil, "", ""
		}
		r.Key, r.Name, r.Endpoint, r.Username = key, in.Name, in.Endpoint, in.Username
		r.Version++
		if in.Version == 0 || previous != in.Username || in.Password != "" {
			// A new account must not inherit the previous account's visible images.
			r.Health, r.HealthCode, r.CheckedAt, r.UnhealthySince = "unknown", "", nil, nil
			r.SyncedAt, r.SyncDueAt, r.SyncUntil, r.SyncToken, r.SyncError = nil, nil, nil, "", ""
			if in.Version > 0 {
				if err := tx.Where("registry_key=?", key).Delete(&platformRegistryImage{}).Error; err != nil {
					return err
				}
			}
		} else if scopeChanged && len(in.SyncNamespaces) > 0 {
			// Drop only out-of-scope local paths. Keep matching cached tags while
			// the new sync runs, and do not modify repository grants.
			remove := tx.Where("registry_key=?", key)
			for _, ns := range in.SyncNamespaces {
				remove = remove.Where("substr(repository,1,?)<>?", len(ns)+1, ns+"/")
			}
			if err := remove.Delete(&platformRegistryImage{}).Error; err != nil {
				return err
			}
		}
		switch {
		case r.Username == "":
			r.KeyID, r.Ciphertext = "", nil
		case in.Password != "":
			if s.vault == nil {
				return ErrOCIDenied
			}
			envelope, err := s.vault.SealRegistryPassword(r.binding(), in.Password)
			if err != nil {
				return err
			}
			r.KeyID, r.Ciphertext = envelope.KeyID, envelope.Ciphertext
		case previous != r.Username || len(r.Ciphertext) == 0:
			return ErrOCIInvalid
		}
		if in.Version == 0 {
			return tx.Create(&r).Error
		}
		return tx.Save(&r).Error
	})
	return registryInfo(r.RegistryInfo), registryWriteError(err)
}

func (s *ProjectCIStore) DeletePlatformRegistry(ctx context.Context, key string, version int) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var r platformRegistry
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("registry_key=?", key).Take(&r).Error; err != nil {
			return err
		}
		var n int64
		if err := tx.Model(&platformGrant{}).Where("registry_key=?", key).Count(&n).Error; err != nil {
			return err
		}
		if n != 0 || r.Version != version {
			return ErrOCIConflict
		}
		if err := tx.Where("registry_key=?", key).Delete(&platformRegistryImage{}).Error; err != nil {
			return err
		}
		return tx.Delete(&r).Error
	})
}

type RegistryGrantInput struct {
	TeamID    uuid.UUID `json:"team_id"`
	Namespace string    `json:"namespace"`
	Writable  bool      `json:"writable"`
}

type RegistryPermission struct {
	Namespace string `json:"namespace"`
	Copy      bool   `json:"copy"`
}

type RegistryGrantChanges struct {
	TeamID     uuid.UUID   `json:"team_id"`
	Namespaces []string    `json:"namespaces"`
	RevokeIDs  []uuid.UUID `json:"revoke_ids"`
	// Legacy inputs: only the namespace matters, not the copy flag.
	Permissions []RegistryPermission `json:"permissions"`
	Writable    bool                 `json:"writable"`
}

func (s *ProjectCIStore) GrantPlatformRegistry(ctx context.Context, key string, in RegistryGrantInput) (oci.NamespaceGrant, error) {
	grants, err := s.UpdatePlatformRegistryGrants(ctx, key, RegistryGrantChanges{TeamID: in.TeamID, Namespaces: []string{in.Namespace}})
	if err != nil {
		return oci.NamespaceGrant{}, err
	}
	return grants[0], nil
}

func (s *ProjectCIStore) UpdatePlatformRegistryGrants(ctx context.Context, key string, in RegistryGrantChanges) ([]oci.NamespaceGrant, error) {
	teamID := in.TeamID
	if in.Permissions != nil && (in.Namespaces != nil || in.Writable) {
		return nil, ErrOCIInvalid
	}
	if teamID == uuid.Nil || len(in.Permissions)+len(in.Namespaces)+len(in.RevokeIDs) == 0 ||
		len(in.Permissions)+len(in.Namespaces) > 128 || len(in.RevokeIDs) > 128 {
		return nil, ErrOCIInvalid
	}
	names := in.Namespaces
	for _, permission := range in.Permissions {
		names = append(names, permission.Namespace)
	}
	seen := make(map[string]bool, len(names))
	grants := make([]oci.NamespaceGrant, 0, len(names))
	for _, name := range names {
		if seen[name] || len(name) > 200 || !oci.ValidPath(name) {
			return nil, ErrOCIInvalid
		}
		seen[name] = true
		grants = append(grants, oci.NamespaceGrant{ID: uuid.NewString(), RegistryKey: key, TeamID: teamID.String(), Namespace: name, Writable: true, Version: 1})
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		lock := clause.Locking{Strength: "UPDATE"}
		if err := tx.Clauses(lock).Where("id=? AND platform_marker IS NULL AND deleted_at IS NULL AND status='active'", teamID.String()).Take(&teamRow{}).Error; err != nil {
			return err
		}
		var r platformRegistry
		if err := tx.Clauses(lock).Where("registry_key=?", key).Take(&r).Error; err != nil {
			return err
		}
		if r.Key != key {
			return ErrOCIInvalid
		}
		if len(names) > 0 {
			var count int64
			if err := tx.Model(&platformGrant{}).Where("registry_key=? AND team_id=? AND namespace IN ?", key, teamID.String(), names).Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				return ErrOCIConflict
			}
		}
		if len(in.RevokeIDs) > 0 {
			res := tx.Where("registry_key=? AND team_id=? AND id IN ?", key, teamID.String(), in.RevokeIDs).Delete(&platformGrant{})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != int64(len(in.RevokeIDs)) {
				return ErrOCIConflict
			}
		}
		if len(grants) == 0 {
			return nil
		}
		return tx.Table((platformGrant{}).TableName()).Create(&grants).Error
	})
	if err != nil {
		return nil, registryWriteError(err)
	}
	return grants, nil
}

func (s *ProjectCIStore) RevokePlatformRegistry(ctx context.Context, key, id string) error {
	res := s.db.WithContext(ctx).Where("registry_key=? AND id=?", key, id).Delete(&platformGrant{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return ErrOCIConflict
	}
	return nil
}

func (s *ProjectCIStore) platformAccess(r platformRegistry) (oci.Access, error) {
	a := oci.Access{Endpoint: r.Endpoint, Username: r.Username}
	if r.Username == "" {
		return a, nil
	}
	if s.vault == nil {
		return a, ErrOCIDenied
	}
	pass, err := s.vault.OpenRegistryPassword(r.binding(), credential.Envelope{KeyID: r.KeyID, Ciphertext: r.Ciphertext})
	a.Password = pass
	return a, err
}

func (s *ProjectCIStore) PlatformRegistryContents(ctx context.Context, teamID, key, namespace, repo string) ([]string, error) {
	fullCatalog := teamID == "" && namespace == ""
	if !fullCatalog && (len(namespace) > 200 || !oci.ValidPath(namespace)) ||
		repo != "" && (len(repo) > 255 || !oci.ValidPath(repo) || !fullCatalog && !strings.HasPrefix(repo, namespace+"/")) {
		return nil, ErrOCIInvalid
	}
	snapshot, err := s.PlatformRegistrySnapshot(ctx, teamID, key)
	if err != nil {
		return nil, err
	}
	items := []string{}
	for _, image := range snapshot.Items {
		if !fullCatalog && !strings.HasPrefix(image.Repository, namespace+"/") {
			continue
		}
		if repo == image.Repository {
			return image.Tags, nil
		}
		if repo == "" {
			items = append(items, image.Repository)
		}
	}
	return items, nil
}

func (s *ProjectCIStore) CheckPlatformRegistry(ctx context.Context, key string) (oci.RegistryInfo, error) {
	var r platformRegistry
	db := s.db.WithContext(ctx)
	if err := db.Where("registry_key=?", key).Take(&r).Error; err != nil {
		return r.RegistryInfo, err
	}
	a, check := s.platformAccess(r)
	defer clear(a.Password)
	work, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if check == nil {
		check = oci.Check(work, a)
	}
	now := time.Now().UTC()
	r.CheckedAt, r.Health, r.HealthCode = &now, "healthy", ""
	var since any
	if check != nil {
		r.Health, r.HealthCode = "unhealthy", oci.SafeError(check)
		since = gorm.Expr("COALESCE(unhealthy_since, ?)", now)
	}
	res := db.Model(&r).Where("version=?", r.Version).Updates(map[string]any{"health_status": r.Health, "health_code": r.HealthCode, "checked_at": now, "unhealthy_since": since})
	if res.Error != nil {
		return r.RegistryInfo, res.Error
	}
	if res.RowsAffected == 0 {
		return r.RegistryInfo, ErrOCIConflict
	}
	if err := db.Where("registry_key=?", key).Take(&r).Error; err != nil {
		return oci.RegistryInfo{}, err
	}
	return registryInfo(r.RegistryInfo), nil
}

func (s *ProjectCIStore) RunRegistryChecks(ctx context.Context, report task.Report) {
	task.Poll(ctx, time.Minute, 1, func(ctx context.Context) error {
		var keys []string
		if err := s.db.WithContext(ctx).Model(&platformRegistry{}).Pluck("registry_key", &keys).Error; err != nil {
			return err
		}
		var checks errgroup.Group
		checks.SetLimit(4)
		for _, key := range keys {
			if ctx.Err() != nil {
				break
			}
			checks.Go(func() error {
				_, err := s.CheckPlatformRegistry(ctx, key)
				return err
			})
		}
		return checks.Wait()
	}, report)
}
