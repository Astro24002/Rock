package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"rock/internal/controlplane/resources"
)

type NamespaceReader interface {
	DiscoverNamespaces(context.Context, string) ([]resources.Namespace, error)
}

type NamespaceStore interface {
	resources.GrantSource
	AssignNamespace(context.Context, uuid.UUID, resources.Grant, bool) error
	BindNamespace(context.Context, uuid.UUID, uuid.UUID, string, uuid.UUID, *uuid.UUID) error
}

func namespaceHandler(d Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		result, err := manageNamespaces(c, d)
		switch {
		case err == nil:
			writeSuccess(c, 200, result)
		case errors.Is(err, resources.ErrKind):
			writeError(c, 400, "INVALID_NAMESPACE_GRANT", "请检查 Namespace、团队和授权参数")
		case errors.Is(err, resources.ErrDenied):
			writeError(c, 403, "NAMESPACE_GRANT_DENIED", "团队、环境或授权范围不匹配")
		case errors.Is(err, resources.ErrChanged):
			writeError(c, 409, "NAMESPACE_CHANGED", "Namespace 不存在、已重建或授权已变化，请刷新后重试")
		case errors.Is(err, resources.ErrRBAC):
			writeError(c, 403, "RESOURCE_READER_DENIED", "Rock 服务账号缺少对应的 Namespace 读取权限")
		case errors.Is(err, resources.ErrLimit):
			writeError(c, 413, "RESOURCE_LIMIT", "命名空间过多，请按完整名称查询")
		default:
			writeError(c, 503, "NAMESPACE_UNAVAILABLE", "集群或授权存储暂时不可用")
		}
	}
}

func manageNamespaces(c *gin.Context, d Dependencies) (any, error) {
	ctx := c.Request.Context()
	actor := sessionFrom(c).User.ID
	name := c.Param("namespace")
	if c.FullPath() == "/v1/admin/namespaces" {
		return d.NamespaceReader.DiscoverNamespaces(ctx, c.Query("name"))
	}
	var teamID uuid.UUID
	if c.Param("team_id") != "" {
		s := scopeFrom(c)
		if s.ActiveTeamID == nil || *s.ActiveTeamID == uuid.Nil {
			return nil, resources.ErrDenied
		}
		teamID = *s.ActiveTeamID
	}
	if c.Request.Method == http.MethodGet {
		return d.NamespaceStore.NamespaceGrants(ctx, teamID)
	}
	if !resourceLabel.MatchString(name) {
		return nil, resources.ErrKind
	}
	if teamID != uuid.Nil {
		var input struct {
			Revision    uuid.UUID  `json:"revision"`
			Environment *uuid.UUID `json:"environment_id"`
		}
		if decodeCommand(c, &input) != nil || input.Revision == uuid.Nil {
			return nil, resources.ErrKind
		}
		return gin.H{"saved": true}, d.NamespaceStore.BindNamespace(ctx, actor, teamID, name, input.Revision, input.Environment)
	}
	if c.Request.Method == http.MethodDelete {
		var input struct {
			Revision uuid.UUID `json:"revision"`
		}
		if decodeCommand(c, &input) != nil || input.Revision == uuid.Nil {
			return nil, resources.ErrKind
		}
		return gin.H{"revoked": true}, d.NamespaceStore.AssignNamespace(ctx, actor, resources.Grant{Namespace: name, Revision: input.Revision}, true)
	}
	var grant resources.Grant
	if decodeCommand(c, &grant) != nil || grant.Team == uuid.Nil || grant.UID == uuid.Nil || grant.Environment != nil || grant.Namespace != "" {
		return nil, resources.ErrKind
	}
	grant.Namespace = name
	live, err := d.NamespaceReader.DiscoverNamespaces(ctx, name)
	if err != nil {
		return nil, err
	}
	if len(live) != 1 || live[0].Name != name || live[0].UID != grant.UID {
		return nil, resources.ErrChanged
	}
	return gin.H{"saved": true}, d.NamespaceStore.AssignNamespace(ctx, actor, grant, false)
}
