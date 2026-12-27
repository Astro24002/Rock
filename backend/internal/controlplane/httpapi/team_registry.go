package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/projectci"
	"strings"
	"time"
)

type registryAccess interface {
	SaveTeamRegistry(context.Context, projectci.TeamRegistry, string, string) error
	TeamRegistryAccess(context.Context, uuid.UUID, string) (projectci.TeamRegistry, []byte, error)
}

var repositoryPath = regexp.MustCompile(`^[a-z0-9]+(?:[._-]+[a-z0-9]+)*(?:/[a-z0-9]+(?:[._-]+[a-z0-9]+)*)*$`)
var errRegistryDenied = errors.New("registry denied access")

func (h handlers) teamRegistry(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.projectCIQueries == nil {
		writeError(c, 503, "UNAVAILABLE", "仓库服务不可用")
		return
	}
	if c.Query("view") == "list" {
		values, err := h.projectCIQueries.ListTeamRegistries(c.Request.Context(), *scopeFrom(c).ActiveTeamID)
		if err != nil {
			writeError(c, 503, "UNAVAILABLE", "读取团队仓库失败")
			return
		}
		writeSuccess(c, 200, values)
		return
	}
	result, err := h.projectCIQueries.FindTeamRegistry(c.Request.Context(), *scopeFrom(c).ActiveTeamID, c.Query("registry_key"))
	if err != nil {
		writeError(c, 503, "UNAVAILABLE", "读取团队仓库失败")
		return
	}
	writeSuccess(c, 200, result)
}
func (h handlers) saveTeamRegistry(c *gin.Context) {
	var input struct {
		Category    string `json:"category"`
		RegistryKey string `json:"registry_key"`
		OriginalKey string `json:"original_registry_key"`
		Endpoint    string `json:"endpoint"`
		Namespace   string `json:"namespace"`
		Username    string `json:"username"`
		Password    string `json:"password"`
		Version     int    `json:"expected_version"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 20000)
	if decodeCommand(c, &input) != nil {
		writeError(c, 400, "INVALID_REGISTRY", "仓库配置格式无效")
		return
	}
	username := strings.TrimSpace(input.Username)
	input.Namespace = strings.TrimSpace(input.Namespace)
	if input.Category != "" && input.Category != "image" && input.Category != "helm" && input.Category != "other" {
		writeError(c, 400, "INVALID_REGISTRY", "仓库类型无效")
		return
	}
	probe := username
	if probe == "" {
		probe = "anonymous"
	}
	name := "registry"
	if credential.Normalize(&name, credential.Registry, &input.Endpoint, &probe) != nil || len(input.Endpoint) > 253 || (input.Namespace != "" && !repositoryPath.MatchString(input.Namespace)) || len(input.Namespace) > 200 || input.Version < 0 || input.Password != "" && (username == "" || !credential.ValidSecret(input.Password)) {
		writeError(c, 400, "INVALID_REGISTRY", "请检查 HTTPS 仓库地址、命名空间和账号")
		return
	}
	access, ok := h.projectCIAccess.(registryAccess)
	if !ok {
		writeError(c, 503, "UNAVAILABLE", "仓库服务不可用")
		return
	}
	config := projectci.TeamRegistry{TeamID: scopeFrom(c).ActiveTeamID.String(), Endpoint: input.Endpoint, Namespace: input.Namespace, Username: username, Version: input.Version}
	config.RegistryKey = projectci.RegistryKey(input.RegistryKey)
	if input.OriginalKey == "" {
		input.OriginalKey = config.RegistryKey
	}
	if !projectci.ValidTemplate(input.OriginalKey) || (input.OriginalKey != config.RegistryKey && input.Version == 0) {
		writeError(c, 400, "INVALID_REGISTRY", "原仓库标识或版本无效")
		return
	}
	config.Category = input.Category
	if config.Category == "" {
		config.Category = "image"
		if input.Version > 0 {
			current, err := h.projectCIQueries.FindTeamRegistry(c.Request.Context(), *scopeFrom(c).ActiveTeamID, input.OriginalKey)
			if err != nil {
				writeError(c, 503, "UNAVAILABLE", "读取仓库配置失败")
				return
			}
			if current != nil {
				config.Category = current.Category
			}
		}
	}
	if !projectci.ValidTemplate(config.RegistryKey) {
		writeError(c, 400, "INVALID_REGISTRY", "仓库标识无效")
		return
	}
	err := access.SaveTeamRegistry(c.Request.Context(), config, input.OriginalKey, input.Password)
	if errors.Is(err, projectci.ErrCredential) {
		writeError(c, 400, "PASSWORD_REQUIRED", "变更仓库或账号时需要填写访问密码")
		return
	}
	if errors.Is(err, projectci.ErrConflict) {
		writeError(c, 409, "CONFLICT", "仓库标识已被使用，或配置版本已变更")
		return
	}
	if err != nil {
		writeError(c, 503, "UNAVAILABLE", "保存仓库失败")
		return
	}
	config.Version++
	writeSuccess(c, 200, config)
}

func (h handlers) registryContent(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	access, ok := h.projectCIAccess.(registryAccess)
	if !ok {
		writeError(c, 503, "UNAVAILABLE", "仓库服务不可用")
		return
	}
	cfg, password, err := access.TeamRegistryAccess(c.Request.Context(), *scopeFrom(c).ActiveTeamID, c.Query("registry_key"))
	defer clear(password)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		writeError(c, 404, "NOT_CONFIGURED", "当前团队尚未配置制品仓库")
		return
	}
	if err != nil {
		writeError(c, 503, "UNAVAILABLE", "读取仓库凭据失败")
		return
	}
	repo := c.Query("repository")
	path := "/v2/_catalog"
	if repo != "" {
		if !registryContains(cfg.Namespace, repo) {
			writeError(c, 400, "INVALID_REPOSITORY", "镜像不属于当前命名空间")
			return
		}
		path = "/v2/" + repo + "/tags/list"
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	items, err := readRegistryList(ctx, cfg, password, path, repo != "")
	if errors.Is(err, errRegistryDenied) {
		writeError(c, 502, "REGISTRY_ACCESS_DENIED", "仓库拒绝访问，请检查账号及读取权限")
		return
	}
	if err != nil {
		writeError(c, 502, "REGISTRY_UNAVAILABLE", "读取镜像仓库失败，请检查连接、证书及账号读取权限")
		return
	}
	if repo == "" {
		// Discover names and tags in one pass so the team inventory need not probe twice.
		type entry struct {
			Repository string   `json:"repository"`
			Tags       []string `json:"tags"`
		}
		inventory := []entry{}
		names := []string{}
		for _, repository := range items {
			tags, err := readRegistryList(ctx, cfg, password, "/v2/"+repository+"/tags/list", true)
			if err != nil {
				writeError(c, 502, "REGISTRY_UNAVAILABLE", "读取制品标签失败")
				return
			}
			packages, err := registryPackages(ctx, cfg, password, repository, tags)
			if err != nil {
				writeError(c, 502, "REGISTRY_UNAVAILABLE", "探测制品类型失败，请检查仓库权限或缩小命名空间范围")
				return
			}
			if len(packages) == 0 {
				continue
			}
			names = append(names, repository)
			if c.Query("view") == "inventory" {
				row := entry{Repository: repository}
				for _, p := range packages {
					row.Tags = append(row.Tags, p.Tag)
				}
				inventory = append(inventory, row)
			}
		}
		if c.Query("view") == "inventory" {
			writeSuccess(c, 200, inventory)
			return
		}
		items = names
	} else {
		packages, err := registryPackages(ctx, cfg, password, repo, items)
		if err != nil {
			writeError(c, 502, "REGISTRY_UNAVAILABLE", "探测制品类型失败")
			return
		}
		if c.Query("view") == "packages" {
			writeSuccess(c, 200, packages)
			return
		}
		items = items[:0]
		for _, pkg := range packages {
			items = append(items, pkg.Tag)
		}
	}
	writeSuccess(c, 200, items)
}

func registryContains(namespace, repository string) bool {
	return repositoryPath.MatchString(repository) && (namespace == "" || strings.HasPrefix(repository, namespace+"/"))
}

func readRegistryList(ctx context.Context, cfg projectci.TeamRegistry, password []byte, path string, tags bool) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	items := []string{}
	query := url.Values{"n": {"500"}}
	for page := 0; page < 200; page++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.Endpoint+path+"?"+query.Encode(), nil)
		if err != nil {
			return nil, err
		}
		if cfg.Username != "" {
			req.SetBasicAuth(cfg.Username, string(password))
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		var data struct {
			Repositories []string
			Tags         []string
		}
		if resp.StatusCode == 200 {
			err = json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&data)
			if err == nil && !tags && data.Repositories == nil {
				err = errors.New("invalid registry catalog")
			}
		} else if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			err = errRegistryDenied
		} else {
			err = errors.New("registry rejected request")
		}
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		batch := data.Repositories
		if tags {
			batch = data.Tags
		}
		for _, item := range batch {
			if tags || registryContains(cfg.Namespace, item) {
				items = append(items, item)
			}
		}
		if len(batch) == 0 || resp.Header.Get("Link") == "" && len(batch) < 500 {
			return items, nil
		}
		last := batch[len(batch)-1]
		if query.Get("last") == last {
			break
		}
		query.Set("last", last)
	}
	return nil, errors.New("registry pagination limit")
}
