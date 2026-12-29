package httpapi

import (
	"errors"

	"github.com/gin-gonic/gin"
	"rock/internal/controlplane/repobrowse"
)

func (h handlers) browseRepository(action string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if h.repositoryBrowser == nil {
			writeError(c, 503, "REPOSITORY_UNAVAILABLE", "仓库读取服务暂不可用。")
			return
		}
		id, err := commandPathID(c.Param("project_id"))
		if err != nil {
			writeError(c, 400, "INVALID_REPOSITORY_REQUEST", "项目地址无效。")
			return
		}
		actor, team := sessionFrom(c).User.ID, *scopeFrom(c).ActiveTeamID
		var result any
		switch action {
		case "candidates":
			result, err = h.repositoryBrowser.Candidates(c.Request.Context(), actor, team, id, c.Query("branch"), c.Query("commit"))
			if errors.Is(err, repobrowse.ErrInvalid) {
				writeError(c, 422, "SOURCE_NOT_SUPPORTED", "请核对分支、完整提交和源码路径。暂不支持链接、子模块或未解析的 LFS 文件。")
				return
			}
			if errors.Is(err, repobrowse.ErrNotFound) {
				writeError(c, 404, "SOURCE_NOT_FOUND", "未找到工程或指定分支的提交，请刷新仓库后重新选择。")
				return
			}
		case "inspect":
			refresh := c.Query("refresh")
			if refresh != "" && refresh != "true" && refresh != "false" {
				writeError(c, 400, "INVALID_REPOSITORY_REQUEST", "刷新参数无效。")
				return
			}
			result, err = h.repositoryBrowser.Read(c.Request.Context(), actor, team, id, c.Query("branch"), refresh == "true")
		case "tree":
			result, err = h.repositoryBrowser.Tree(c.Request.Context(), actor, team, id, c.Query("snapshot"), c.Query("path"))
		case "blob":
			result, err = h.repositoryBrowser.Blob(c.Request.Context(), actor, team, id, c.Query("snapshot"), c.Query("path"))
		}
		if err != nil {
			status, code, message := 502, "REPOSITORY_CONNECTION_FAILED", "无法读取远程仓库，请检查仓库地址、服务连通性和 HTTPS 证书。"
			switch {
			case errors.Is(err, repobrowse.ErrDenied):
				status, code, message = 403, "ACCESS_DENIED", "无权读取此项目的仓库。"
			case errors.Is(err, repobrowse.ErrNotFound):
				status, code, message = 404, "REPOSITORY_NOT_FOUND", "项目、分支或文件不存在，请刷新仓库。"
			case errors.Is(err, repobrowse.ErrCredential):
				status, code, message = 409, "REPOSITORY_CREDENTIAL_UNAVAILABLE", "绑定的 Git 凭据已失效，请由团队管理员在项目配置中检查仓库授权。"
			case errors.Is(err, repobrowse.ErrAuthentication):
				status, code, message = 502, "REPOSITORY_AUTHENTICATION_FAILED", "仓库拒绝访问，请检查项目绑定的 Git 凭据及仓库读取权限。"
			case errors.Is(err, repobrowse.ErrInvalid):
				status, code, message = 400, "INVALID_REPOSITORY_REQUEST", "仓库读取参数无效，目前支持 HTTPS 仓库。"
			case errors.Is(err, repobrowse.ErrExpired):
				status, code, message = 409, "REPOSITORY_SNAPSHOT_EXPIRED", "仓库快照已过期或项目授权已变化，请刷新仓库。"
			case errors.Is(err, repobrowse.ErrLimit):
				status, code, message = 422, "REPOSITORY_LIMIT_EXCEEDED", "仓库超过首版读取上限，请通过开发空间查看。"
			case errors.Is(err, repobrowse.ErrBusy):
				status, code, message = 429, "REPOSITORY_BUSY", "仓库读取繁忙，请稍后重试。"
			case errors.Is(err, repobrowse.ErrUnavailable):
				status, code, message = 503, "REPOSITORY_UNAVAILABLE", "仓库读取服务暂不可用。"
			}
			writeError(c, status, code, message)
			return
		}
		writeSuccess(c, 200, result)
	}
}
