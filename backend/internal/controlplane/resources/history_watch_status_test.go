package resources

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/credential"
)

type watchStatusStore struct {
	HistoryStore
	grants []Grant
}

func (s *watchStatusStore) NamespaceGrants(context.Context, uuid.UUID) ([]Grant, error) {
	return s.grants, nil
}

func (*watchStatusStore) PruneHistory(context.Context, time.Time) error {
	return ErrUnavailable
}

func TestHistoryWatchHeartbeat(t *testing.T) {
	emptyMount := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		store := &watchStatusStore{grants: []Grant{{Namespace: "demo", Team: uuid.New(), UID: uuid.New(), Revision: uuid.New()}}}
		h := History{Reader: &Reader{serviceAccount: emptyMount}, Store: store, Vault: &credential.Vault{}}
		watches, cleanups := 0, 0
		h.Run(ctx, func(next time.Time, err error) {
			watches++
			require.Equal(t, 15*time.Second, time.Until(next))
			switch watches {
			case 2:
				// Failed streams remain unhealthy through their retry backoff.
				require.ErrorIs(t, err, ErrUnavailable)
				store.grants = nil
			case 3:
				require.NoError(t, err, "removed streams cannot poison future polls")
				cancel()
			}
		}, func(next time.Time, err error) {
			cleanups++
			require.Equal(t, time.Hour, time.Until(next))
			require.ErrorIs(t, err, ErrUnavailable)
		})
		require.Equal(t, 3, watches)
		require.Equal(t, 1, cleanups)
	})
}
