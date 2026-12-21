package projectci

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"

	"rock/internal/controlplane/verification"
)

const verifyAccount = "rock-verifier"

var planDigest = regexp.MustCompile("^sha256:[a-f0-9]{64}$")

func verificationContract(v verification.Record) (command, arg, output, expected string) {
	if v.DeploymentID != "" {
		return "/verify-deployment", v.Subject, "verified-plan-hash", v.PlanHash
	}
	return "/verify", v.Image, "verified-image", v.Image
}

func verificationWorkflow(v verification.Record) map[string]any {
	command, arg, output, _ := verificationContract(v)
	return map[string]any{
		"apiVersion": "argoproj.io/v1alpha1", "kind": "Workflow",
		"metadata": map[string]any{"name": v.WorkflowName, "namespace": v.Namespace, "labels": map[string]string{"rock.dev/verification-id": v.ID, "rock.dev/team-id": v.TeamID}, "annotations": map[string]string{"rock.dev/policy-hash": v.PolicyHash}},
		"spec": map[string]any{
			"entrypoint": "verify", "serviceAccountName": verifyAccount, "activeDeadlineSeconds": 600, "ttlStrategy": map[string]int{"secondsAfterCompletion": 3600},
			"templates": []any{map[string]any{
				"name": "verify", "container": map[string]any{"image": v.Verifier, "command": []string{command}, "args": []string{arg}, "securityContext": map[string]any{"runAsNonRoot": true, "allowPrivilegeEscalation": false, "capabilities": map[string]any{"drop": []string{"ALL"}}}},
				"outputs": map[string]any{"parameters": []any{map[string]any{"name": output, "globalName": output, "valueFrom": map[string]string{"path": "/tmp/" + output}}}},
			}},
		},
	}
}

func (a *ArgoClient) Verify(ctx context.Context, in Input, v *verification.Record) error {
	command, arg, output, expected := verificationContract(*v)
	if v.DeploymentID != "" {
		if v.Image != "" || v.OriginID != "" || v.ProjectID != "" || !planDigest.MatchString(expected) || !json.Valid([]byte(arg)) || len(arg) > 60000 {
			return ErrInvalid
		}
	} else if !verification.Pinned(v.Image) {
		return ErrInvalid
	}
	if !verification.Pinned(v.Verifier) || in.Run.Configuration.Namespace != v.Namespace || v.WorkflowName == "" {
		return ErrInvalid
	}
	path := "workflows/" + url.PathEscape(v.Namespace)
	data, err := a.request(ctx, in, http.MethodGet, path+"/"+url.PathEscape(v.WorkflowName), nil, 4<<20)
	if errors.Is(err, ErrRemoteMissing) && v.WorkflowUID == "" {
		data, err = a.request(ctx, in, http.MethodPost, path, map[string]any{"workflow": verificationWorkflow(*v)}, 4<<20)
	}
	if err != nil {
		return err
	}
	var w argoWorkflow
	if json.Unmarshal(data, &w) != nil {
		return ErrInvalid
	}
	m := w.Metadata
	if m.Name != v.WorkflowName || m.Namespace != v.Namespace || m.UID == "" || len(m.UID) > 64 || v.WorkflowUID != "" && m.UID != v.WorkflowUID || m.Labels["rock.dev/verification-id"] != v.ID || m.Labels["rock.dev/team-id"] != v.TeamID || m.Annotations["rock.dev/policy-hash"] != v.PolicyHash {
		return ErrInvalid
	}
	var templates []struct {
		Name      string
		Container struct {
			Image         string
			Command, Args []string
		}
		Outputs struct {
			Parameters []struct {
				Name, GlobalName string
				ValueFrom        map[string]json.RawMessage
			}
		}
	}
	var account, entry string
	if json.Unmarshal(w.Spec["serviceAccountName"], &account) != nil || account != verifyAccount || json.Unmarshal(w.Spec["entrypoint"], &entry) != nil || entry != "verify" || json.Unmarshal(w.Spec["templates"], &templates) != nil || len(templates) != 1 || templates[0].Name != "verify" {
		return ErrInvalid
	}
	c := templates[0].Container
	if c.Image != v.Verifier || len(c.Command) != 1 || c.Command[0] != command || len(c.Args) != 1 || c.Args[0] != arg {
		return ErrInvalid
	}
	params := templates[0].Outputs.Parameters
	var outputPath string
	if len(params) != 1 || params[0].Name != output || params[0].GlobalName != output || len(params[0].ValueFrom) != 1 || json.Unmarshal(params[0].ValueFrom["path"], &outputPath) != nil || outputPath != "/tmp/"+output {
		return ErrInvalid
	}
	v.WorkflowUID = m.UID
	v.Status, v.Reason, v.Step = "running", "", ""
	pods := 0
	for _, node := range w.Status.Nodes {
		if node.Type == "Pod" {
			pods++
			switch node.Phase {
			case "Succeeded", "Failed", "Error", "Pending", "Running":
				v.Step = node.Phase
			}
		}
	}
	switch w.Status.Phase {
	case "Succeeded":
		outputs := w.Status.Outputs.Parameters
		if pods == 1 && v.Step == "Succeeded" && len(outputs) == 1 && outputs[0].Name == output && outputs[0].Value == expected {
			v.Status = "passed"
		} else {
			v.Status, v.Reason = "inconclusive", "MISSING_EVIDENCE"
		}
	case "Failed":
		v.Status, v.Reason = "failed", "VERIFY_FAILED"
	case "Error":
		v.Status, v.Reason = "inconclusive", "WORKFLOW_ERROR"
	}
	return nil
}

func (a *ArgoClient) EnsureVerification(ctx context.Context, in Input, v verification.Record) (VerificationResult, error) {
	if err := a.Verify(ctx, in, &v); err != nil {
		return VerificationResult{}, err
	}
	return VerificationResult{WorkflowUID: v.WorkflowUID, Status: v.Status, Reason: v.Reason, Step: v.Step}, nil
}
