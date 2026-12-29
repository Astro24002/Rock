package httpapi

import (
	"errors"
	"os"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/repobrowse"
)

func snapshotsEnabled(projectID uuid.UUID) bool {
	return os.Getenv("ROCK_SOURCE_ROOT") != "" && projectci.BuildEnabled(projectID)
}

func (h handlers) ciSnapshot(c *gin.Context) {
	p, ok := h.ciProject(c)
	if !ok {
		return
	}
	store, ok := h.projectCIAccess.(*persistence.ProjectCIStore)
	if !ok || !snapshotsEnabled(p.ID) {
		ciError(c, projectci.ErrNotConfigured)
		return
	}
	ctx := c.Request.Context()
	var out any
	var err error
	switch {
	case c.Request.Method == "POST":
		var input struct {
			Branch string `json:"branch"`
			Commit string `json:"commit"`
			Tree   string `json:"tree_digest"`
		}
		if decodeCommand(c, &input) != nil || !projectci.ValidCommit(input.Commit) || !strings.HasPrefix(input.Tree, "sha256:") || len(input.Tree) != 71 {
			writeError(c, 422, "INVALID_SNAPSHOT", "请重新选择源码提交。")
			return
		}
		out, err = store.ImportGitSnapshot(ctx, p, sessionFrom(c).User.ID, input.Branch, input.Commit, input.Tree)
	case c.Param("snapshot_id") != "":
		id, e := commandPathID(c.Param("snapshot_id"))
		if e != nil || id == uuid.Nil {
			writeError(c, 400, "INVALID_SNAPSHOT", "快照地址无效。")
			return
		}
		out, err = store.SnapshotCandidates(ctx, p, id)
	default:
		var rows []persistence.GitSnapshot
		rows, err = store.GitSnapshots(ctx, p)
		out = gin.H{"items": rows}
	}
	switch {
	case err == nil:
		writeSuccess(c, 200, out)
	case errors.Is(err, repobrowse.ErrDenied):
		writeError(c, 403, "ACCESS_DENIED", "无权访问此快照。")
	case errors.Is(err, repobrowse.ErrNotFound):
		writeError(c, 404, "SOURCE_NOT_FOUND", "未找到快照或指定的提交。")
	case errors.Is(err, repobrowse.ErrInvalid), errors.Is(err, repobrowse.ErrExpired), errors.Is(err, repobrowse.ErrLimit):
		writeError(c, 422, "INVALID_SNAPSHOT", "源码已变更或超过快照限制，请重新选择。")
	default:
		writeError(c, 503, "SNAPSHOT_UNAVAILABLE", "无法读取或保存快照，请检查源码访问权限和存储状态。")
	}
}
