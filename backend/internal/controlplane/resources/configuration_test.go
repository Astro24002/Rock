package resources

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestConfigurationFields(t *testing.T) {
	const text = "  line one\nline two\n"
	encoded := base64.StdEncoding.EncodeToString([]byte(text))
	r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case nsPath:
			io.WriteString(w, activeNS)
		case nsPath + "/secrets/app", nsPath + "/configmaps/app":
			fmt.Fprintf(w, `{"metadata":{"namespace":"dev","name":"app","uid":%q,"resourceVersion":"41","annotations":{"data":"never-echo"}},"data":{"password":%q,"binary":"/wA=","empty":""},"binaryData":{"other":"never-echo-secret"}}`, podUID, encoded)
		default:
			t.Errorf("unexpected request %s", req.URL.Path)
		}
	})
	uid := uuid.MustParse(podUID)
	cm, err := r.Configuration(t.Context(), testTeam, "dev", "configmaps", "app", uid)
	require.NoError(t, err)
	require.Equal(t, encoded, cm.Data["password"])
	view, err := r.Configuration(t.Context(), testTeam, "dev", "secrets", "app", uid)
	require.NoError(t, err)
	data, err := json.Marshal(view)
	require.NoError(t, err)
	require.NotContains(t, string(data), encoded)
	require.NotContains(t, string(data), "never-echo")
	require.Equal(t, "[redacted]", view.Data["password"])
	for k, want := range map[string]SecretValue{"password": {Value: text}, "binary": {Value: "ff00", Binary: true}, "empty": {}} {
		v, err := r.SecretField(t.Context(), testTeam, "dev", "app", uid, "41", k)
		require.NoError(t, err)
		require.Equal(t, want, v)
	}
	for _, k := range []string{"password", "missing"} {
		_, err = r.SecretField(t.Context(), testTeam, "dev", "app", uid, "40", k)
		require.ErrorIs(t, err, ErrChanged)
	}
	_, err = r.SecretField(t.Context(), testTeam, "dev", "app", uuid.New(), "41", "password")
	require.ErrorIs(t, err, ErrChanged)
	_, err = r.SecretField(t.Context(), uuid.New(), "dev", "app", uid, "41", "password")
	require.ErrorIs(t, err, ErrDenied)
}
