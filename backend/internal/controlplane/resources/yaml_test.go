package resources

import (
	"io"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestLiveManifestYAML(t *testing.T) {
	const metadata = `"metadata":{"namespace":"dev","name":"api.v1","uid":"` + podUID + `","managedFields":[{"manager":"test-manager"}],"annotations":{"kubectl.kubernetes.io/last-applied-configuration":"saved-copy"}}`
	r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case nsPath:
			io.WriteString(w, activeNS)
		case podsPath + "/api.v1":
			io.WriteString(w, `{"apiVersion":"v1","kind":"Pod",`+metadata+`,"spec":{"containers":[{"env":[{"name":"TAG","value":"actual-value"}]}],"priority":9007199254740993},"status":{"phase":"Running"}}`)
		case nsPath + "/secrets/api.v1", nsPath + "/configmaps/api.v1":
			io.WriteString(w, `{"apiVersion":"v1","kind":"Secret",`+metadata+`,"data":{"token":"cHJpdmF0ZQ=="},"stringData":{"pass":"private"}}`)
		default:
			t.Errorf("unexpected request: %s", req.URL.Path)
		}
	})
	uid := uuid.MustParse(podUID)
	y, err := r.ManifestYAML(t.Context(), testTeam, "dev", "pods", "api.v1", uid)
	require.NoError(t, err)
	require.NotContains(t, y, "managedFields")
	for _, s := range []string{"saved-copy", "actual-value", "9007199254740993", "phase: Running"} {
		require.Contains(t, y, s)
	}
	y, err = r.ManifestYAML(t.Context(), testTeam, "dev", "secrets", "api.v1", uid)
	require.NoError(t, err)
	for _, s := range []string{"token:", "pass:", "[redacted]"} {
		require.Contains(t, y, s)
	}
	for _, s := range []string{"managedFields", "saved-copy", "private", "cHJpdmF0ZQ=="} {
		require.NotContains(t, y, s)
	}
	for _, tc := range []struct {
		kind, name string
		id         uuid.UUID
		cause      error
	}{
		{"pods", "api.v1", uuid.New(), ErrChanged}, {"configmaps", "api.v1", uid, ErrChanged},
		{"pods", "../api.v1", uid, ErrKind}, {"namespaces", "dev", uid, ErrKind},
	} {
		out, err := r.ManifestYAML(t.Context(), testTeam, "dev", tc.kind, tc.name, tc.id)
		require.ErrorIs(t, err, tc.cause)
		require.Empty(t, out)
	}
}

func TestIngressClassSuggestions(t *testing.T) {
	r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.RequestURI {
		case nsPath:
			io.WriteString(w, activeNS)
		case "/apis/networking.k8s.io/v1/ingressclasses?limit=100":
			io.WriteString(w, `{"apiVersion":"meta.k8s.io/v1","kind":"PartialObjectMetadataList","items":[{"metadata":{"uid":"`+podUID+`","name":"traefik"}}]}`)
		default:
			t.Errorf("unexpected request: %s", req.RequestURI)
		}
	})
	items, err := r.IngressClasses(t.Context(), testTeam, "dev")
	require.NoError(t, err)
	require.Equal(t, []string{"traefik"}, items)
	_, err = r.IngressClasses(t.Context(), testTeam, "prod")
	require.ErrorIs(t, err, ErrDenied)
}

func TestServiceAndIngressNames(t *testing.T) {
	for _, kind := range []string{"Ingress", "Service"} {
		doc := objectMap{"apiVersion": createKinds[kind].version, "kind": kind, "metadata": objectMap{"name": "rock.check"}}
		_, _, err := prepareManifest(doc, Grant{Namespace: "dev"})
		if kind == "Service" {
			require.ErrorContains(t, err, "点号")
		} else {
			require.NoError(t, err)
		}
	}
}
