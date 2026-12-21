package delivery

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestLogTail(t *testing.T) {
	for _, end := range []string{"", "\n"} {
		tail := logTail("old\n"+strings.Repeat("ok\n", 199)+"last"+end, "abc")
		require.Len(t, strings.Split(tail, "\n"), 200)
		require.NotContains(t, tail, "old")
	}
	require.Equal(t, "[redacted]", logTail("-----BEGIN RSA PRIVATE KEY-----\nbody\n", "abc"))
	require.Equal(t, "[redacted]", logTail("body\n-----END PRIVATE KEY-----", "abc"))
}

func TestRuntimeTerminatingPod(t *testing.T) {
	current := "sha256:" + strings.Repeat("a", 64)
	old := Instance{Phase: "Terminating", Digest: "sha256:" + strings.Repeat("b", 64)}
	dep := Change{Kind: "Deployment", Action: "unchanged", Ready: true}
	svc := Change{Kind: "Service", Action: "unchanged"}
	for _, tc := range []struct {
		name, health string
		pods         []Instance
	}{
		{"replacement draining", "progressing", []Instance{{Phase: "Running", Digest: current, Ready: true}, old}},
		{"only draining", "degraded", []Instance{old}},
		{"unproven replacement", "unknown", []Instance{{Phase: "Running", Ready: true}, old}},
		{"converged", "healthy", []Instance{{Phase: "Running", Digest: current, Ready: true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := RuntimeComponent{Image: "registry.example/team/app@" + current, Desired: 1, Instances: tc.pods}
			c.evaluate(dep, svc)
			require.Equal(t, tc.health, c.Health)
		})
	}
}

func TestRuntimeHealth(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	old := "sha256:" + strings.Repeat("b", 64)
	live := Change{Kind: "Deployment", Action: "unchanged", Ready: true}
	svc := Change{Kind: "Service", Action: "unchanged"}
	for _, tc := range []struct {
		name, other, action, expected string
		rolling, missing              bool
	}{
		{"current", digest, "unchanged", "healthy", false, false},
		{"mixed", old, "unchanged", "progressing", true, false},
		{"missing", "", "unchanged", "degraded", false, true},
		{"unknown", "", "unchanged", "unknown", false, false},
		{"wrong template", old, "update", "drifted", false, false},
		{"unproven index", old, "unchanged", "unknown", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := RuntimeComponent{Image: "registry.example/team/api@" + digest, Desired: 2, Instances: []Instance{{Digest: digest, Ready: true}}}
			if !tc.missing {
				c.Instances = append(c.Instances, Instance{Digest: tc.other, Ready: true})
			}
			dep := live
			dep.Action = tc.action
			dep.Rolling = tc.rolling
			c.evaluate(dep, svc)
			require.Equal(t, tc.expected, c.Health)
		})
	}
	now := time.Now().UTC()
	s := RuntimeState{Health: "healthy", LastSuccess: &now}
	require.Equal(t, "healthy", s.At(now.Add(89*time.Second)).Health)
	require.Equal(t, "unknown", s.At(now.Add(90*time.Second)).Health)
	s.Error = "UNREACHABLE"
	require.Equal(t, "unknown", s.At(now).Health)
}
