package httpapi

import (
	"github.com/gin-gonic/gin"
	"net/http"
	"rock/internal/controlplane/projectci"
	"strings"
)

func (h handlers) teamCISecretRefs(c *gin.Context) {
	if !h.workflowStoreReady(c) {
		return
	}
	ctx, team := c.Request.Context(), *scopeFrom(c).ActiveTeamID
	if c.Request.Method == http.MethodGet {
		refs, err := h.projectCIQueries.ListCISecretRefs(ctx, team)
		if !ciError(c, err) {
			writeSuccess(c, 200, refs)
		}
		return
	}
	var ref projectci.SecretRef
	if decodeCommand(c, &ref) != nil || !ref.Valid() {
		writeError(c, 400, "INVALID_COMMAND", "请输入有效的 Secret 名称和用途。")
		return
	}
	ref.TeamID = team.String()
	var err error
	if c.Request.Method == http.MethodPut {
		err = h.projectCIQueries.RenameCISecretRef(ctx, ref, c.Param("original"))
	} else if strings.HasSuffix(c.FullPath(), "/remove") {
		err = h.projectCIQueries.DeleteCISecretRef(ctx, ref)
	} else {
		err = h.projectCIQueries.SaveCISecretRef(ctx, ref)
	}
	if !ciError(c, err) {
		writeSuccess(c, 200, ref)
	}
}
