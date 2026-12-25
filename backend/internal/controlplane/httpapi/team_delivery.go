package httpapi

import (
	"github.com/gin-gonic/gin"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/team"
)

func deliveryTargets(role *team.Role, targets []credential.DeploymentTarget) any {
	if role != nil && role.Has(team.RoleAdmin) {
		return targets
	}
	items := make([]gin.H, 0, len(targets))
	for _, target := range targets {
		items = append(items, gin.H{"id": target.ID, "name": target.Name, "environment_id": target.EnvironmentID, "kind": target.Kind, "version": target.Version})
	}
	return items
}

func (h handlers) teamDelivery(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.projectCIAccess == nil {
		writeError(c, 503, "UNAVAILABLE", "环境服务不可用")
		return
	}
	scope := scopeFrom(c)
	envs, targets, err := h.projectCIAccess.DeliveryCatalogue(c.Request.Context(), *scope.ActiveTeamID)
	if err != nil {
		writeError(c, 503, "UNAVAILABLE", "环境服务不可用")
		return
	}
	writeSuccess(c, 200, gin.H{"environments": envs, "targets": deliveryTargets(scope.MembershipRole, targets)})
}
