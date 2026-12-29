package persistence

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/repobrowse"
)

type BatchPreview struct {
	Batch   projectci.BuildBatch `json:"batch"`
	Receipt string               `json:"receipt,omitempty"`
}

func (s *ProjectCIStore) batchReceipt(batch projectci.BuildBatch) (string, error) {
	data, err := json.Marshal(batch)
	if err != nil {
		return "", err
	}
	return s.vault.Commitment(data, "rock.ci.batch.v1")
}

// Expiry is checked in the command transaction so a lost response can be replayed.
func (s *ProjectCIStore) VerifyBatch(p project.Project, actor uuid.UUID, preview BatchPreview) bool {
	b := preview.Batch
	if b.TeamID != p.TeamID || b.ProjectID != p.ID || b.ActorID != actor || preview.Receipt == "" {
		return false
	}
	expected, err := s.batchReceipt(b)
	return err == nil && hmac.Equal([]byte(expected), []byte(preview.Receipt))
}

func (s *ProjectCIStore) PreflightBatch(ctx context.Context, p project.Project, actor, snapshot uuid.UUID, plans []projectci.BatchPlan) (BatchPreview, error) {
	var result BatchPreview
	if len(plans) == 0 || len(plans) > projectci.MaxBatchPlans || snapshot == uuid.Nil || actor == uuid.Nil {
		return result, projectci.ErrInvalid
	}
	seen := map[uuid.UUID]bool{}
	for _, plan := range plans {
		if plan.ID == uuid.Nil || plan.Version < 1 || seen[plan.ID] {
			return result, projectci.ErrInvalid
		}
		seen[plan.ID] = true
	}
	meta, f, err := s.OpenGitSnapshot(ctx, p, snapshot)
	if err != nil {
		return result, err
	}
	defer f.Close()
	b := projectci.BuildBatch{ID: uuid.New(), TeamID: p.TeamID, ProjectID: p.ID, ActorID: actor, SnapshotID: snapshot, Branch: meta.Branch, Commit: meta.Commit, Namespace: os.Getenv("ROCK_POD_NAMESPACE")}
	valid := true
	targets := map[string]bool{}
	for _, plan := range plans {
		item := projectci.BatchItem{BatchPlan: plan, RunID: uuid.New()}
		cfg, err := s.PlanConfig(ctx, p, item.RunID, b.Branch, b.Commit, projectci.PlanSelection{ID: plan.ID, Version: plan.Version, SnapshotID: snapshot.String(), Tree: meta.TreeDigest})
		switch {
		case errors.Is(err, projectci.ErrPlanChanged):
			item.Issue = "方案已变更或停用"
		case errors.Is(err, projectci.ErrCredential):
			item.Issue = "仓库授权已失效"
		case errors.Is(err, projectci.ErrInvalid):
			item.Issue = "快照或目标路径无效"
		case err != nil:
			return result, err
		default:
			item.Build, item.RegistryVersion = *cfg.Dockerfile, cfg.RegistryVersion
			if _, err = f.Seek(0, io.SeekStart); err != nil {
				return result, err
			}
			// Use the executor's exact context and compressed-size checks, without publishing anything.
			data, e := compressContext(ctx, f, cfg.Dockerfile)
			clear(data)
			switch {
			case errors.Is(e, repobrowse.ErrLimit):
				item.Issue = "构建上下文超出限制"
			case e != nil:
				item.Issue = "请检查快照中的构建目录和 Dockerfile"
			case targets[item.Build.Target]:
				item.Issue = "镜像标签冲突"
			}
			targets[item.Build.Target] = true
		}
		valid = valid && item.Issue == ""
		b.Items = append(b.Items, item)
	}
	b.ExpiresAt = time.Now().UTC().Add(5 * time.Minute)
	result.Batch = b
	if valid {
		result.Receipt, err = s.batchReceipt(b)
	}
	return result, err
}
