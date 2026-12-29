package resources

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/credential"
)

type historyRecorder struct {
	HistoryStore
	rows    []Snapshot
	deleted uuid.UUID
	seen    map[uuid.UUID]bool
}

func (r *historyRecorder) SnapshotPayload(_ context.Context, scope string, id uint64) ([]byte, error) {
	for _, s := range r.rows {
		if s.Scope == scope && s.ID == id {
			return s.Ciphertext, nil
		}
	}
	return nil, ErrChanged
}

func TestHistoryDivergenceOnlyForEditedFields(t *testing.T) {
	vault, err := credential.NewVault(credential.Keyring{ActiveKeyID: "test", Keys: map[string][]byte{"test": bytes.Repeat([]byte{1}, 32)}, IdempotencyKey: make([]byte, 32)})
	require.NoError(t, err)
	store := &historyRecorder{}
	h := History{Store: store, Vault: vault}
	result := HistoryResult{}
	for i, port := range []int{80, 80, 81, 82, 83} {
		s := Snapshot{ID: uint64(i + 1), Scope: "test", ResourceVersion: fmt.Sprint(i + 1)}
		if i == 0 || i == 2 {
			s.Edit = &HistoryEdit{Fields: []string{"port:0/port"}}
		}
		data := fmt.Sprintf(`{"kind":"Service","spec":{"type":"ClusterIP","ports":[{"port":%d,"targetPort":%d}]}}`, port, 8000+i)
		require.NoError(t, h.seal(&s, []byte(data)))
		store.rows = append(store.rows, s)
		s.Ciphertext = nil
		result.Versions = append([]Snapshot{s}, result.Versions...)
	}
	h.compareEdits(t.Context(), &result)
	require.False(t, result.Incomplete)
	for _, v := range result.Versions {
		if v.ID == 4 {
			require.Equal(t, []string{"port:0/port"}, v.Diverged)
		} else {
			require.Empty(t, v.Diverged)
		}
		require.Empty(t, v.Ciphertext)
	}
}

func (r *historyRecorder) Capture(_ context.Context, _ Grant, s Snapshot) error {
	r.rows = append(r.rows, s)
	return nil
}
func (r *historyRecorder) MarkMissing(_ context.Context, _ Grant, _ string, seen map[uuid.UUID]bool, _ time.Time) error {
	r.seen = seen
	return nil
}
func (r *historyRecorder) RemoveObject(_ context.Context, _ Grant, _ string, uid uuid.UUID, _ time.Time) error {
	r.deleted = uid
	return nil
}
func (r *historyRecorder) ReadHistory(_ context.Context, _ Grant, _, _ string, _ uuid.UUID, _ uint64, _ time.Time) (HistoryResult, error) {
	return HistoryResult{Versions: r.rows[1:]}, nil
}

func TestHistoryEmptyMetadataList(t *testing.T) {
	const header = `{"apiVersion":"meta.k8s.io/v1","kind":"PartialObjectMetadataList","metadata":{"resourceVersion":"42"}`
	for _, tc := range []struct {
		name, kind, response string
		ok                   bool
	}{
		{"empty pods", "pods", header + `,"items":null}`, true},
		{"empty secrets", "secrets", header + `,"items":null}`, true},
		{"omitted", "pods", header + `}`, false},
		{"ordinary list", "configmaps", header + `,"items":null}`, false},
		{"missing version", "pods", `{"kind":"PartialObjectMetadataList","apiVersion":"meta.k8s.io/v1","items":null}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := testAPIReader(t, func(w http.ResponseWriter, req *http.Request) {
				switch {
				case req.URL.Path == nsPath:
					io.WriteString(w, activeNS)
				case req.URL.Query().Get("watch") == "true":
					assert.Equal(t, "42", req.URL.Query().Get("resourceVersion"))
				default:
					io.WriteString(w, tc.response)
				}
			})
			store := &historyRecorder{}
			w := historyStream{History: &History{Store: store, Reader: r}, grant: Grant{Namespace: "dev", Team: testTeam, UID: uuid.MustParse(nsUID)}, kind: tc.kind, path: nsPath + "/" + tc.kind}
			err := w.cycle(t.Context())
			if tc.ok {
				require.NoError(t, err)
				require.NotNil(t, store.seen)
				require.Empty(t, store.seen)
				require.Equal(t, "42", w.rv)
			} else {
				require.ErrorIs(t, err, ErrChanged)
				require.Nil(t, store.seen)
			}
		})
	}
}

func TestHistoryWatch(t *testing.T) {
	g := Grant{Namespace: "dev", Team: testTeam, UID: uuid.MustParse(nsUID)}
	obj := func(rv, value string) string {
		return fmt.Sprintf(`{"metadata":{"namespace":"dev","name":"api","uid":"%s","resourceVersion":"%s","annotations":{"kubectl.kubernetes.io/last-applied-configuration":"do-not-store"},"managedFields":[{"manager":"helm","time":"2026-12-01"},{"manager":"controller","subresource":"status","time":"2026-12-02"}]},"data":{"foo":"%s"},"status":{"counter":"%s"}}`, podUID, rv, value, rv)
	}
	r := testAPIReader(t, func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.URL.Path == nsPath:
			io.WriteString(w, activeNS)
		case req.URL.Query().Get("watch") == "true":
			assert.Equal(t, "1", req.URL.Query().Get("resourceVersion"))
			fmt.Fprintln(w, `{"type":"MODIFIED","object":`+obj("2", "first")+`}`)
			fmt.Fprintln(w, `{"type":"MODIFIED","object":`+obj("3", "second")+`}`)
			fmt.Fprintln(w, `{"type":"DELETED","object":`+obj("4", "second")+`}`)
		case req.URL.Query().Get("limit") == "1":
			io.WriteString(w, `{}`)
		default:
			io.WriteString(w, `{"metadata":{"resourceVersion":"1"},"items":[`+obj("1", "first")+`]}`)
		}
	})
	vault, err := credential.NewVault(credential.Keyring{ActiveKeyID: "test", Keys: map[string][]byte{"test": bytes.Repeat([]byte{1}, 32)}, IdempotencyKey: make([]byte, 32)})
	require.NoError(t, err)
	store := &historyRecorder{}
	h := &History{Store: store, Vault: vault, Reader: r}
	w := historyStream{History: h, grant: g, kind: "configmaps", path: nsPath + "/configmaps", digests: map[uuid.UUID]string{}}
	require.NoError(t, w.cycle(t.Context()))
	require.Len(t, store.rows, 2)
	require.True(t, store.seen[uuid.MustParse(podUID)])
	require.Equal(t, uuid.MustParse(podUID), store.deleted)
	require.Equal(t, "4", w.rv)
	require.Equal(t, "helm", store.rows[1].Manager)
	require.NotContains(t, string(store.rows[1].Ciphertext), "second")
	read := func() (HistoryResult, error) {
		return h.Read(t.Context(), testTeam, "dev", "configmaps", "api", uuid.MustParse(podUID), 1)
	}
	result, err := read()
	require.NoError(t, err)
	require.Contains(t, result.YAML, "foo: second")
	for _, key := range []string{"do-not-store", "managedFields", "status:"} {
		require.NotContains(t, result.YAML, key)
	}
	store.rows[1].Ciphertext[0] ^= 1
	_, err = read()
	require.ErrorIs(t, err, ErrUnavailable)
	s, data, err := snapshot(g, "secrets", "LIST", []byte(obj("9", "sensitive")))
	require.NoError(t, err)
	require.Empty(t, data)
	require.Empty(t, s.Manager)
}
