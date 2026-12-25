package task

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPollCycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now().UTC()
		failed := errors.New("claim failed")
		calls, reports := 0, 0
		Poll(ctx, time.Minute, 3, func(context.Context) error {
			calls++
			switch calls {
			case 2:
				return failed
			case 6:
				cancel()
			}
			return nil
		}, func(next time.Time, err error) {
			reports++
			require.Equal(t, start.Add(time.Duration(reports)*time.Minute), next)
			if reports == 1 {
				require.ErrorIs(t, err, failed)
				require.Equal(t, 2, calls)
			} else {
				require.NoError(t, err)
				require.Equal(t, 5, calls)
			}
		})
		require.Equal(t, 2, reports, "shutdown must not overwrite the last complete cycle")
		require.Equal(t, 6, calls)
	})
}

func TestPollSlowCycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now().UTC()
		var deadlines []time.Time
		Poll(ctx, time.Second, 1, func(context.Context) error {
			if len(deadlines) == 0 {
				time.Sleep(3500 * time.Millisecond)
			}
			return nil
		}, func(next time.Time, err error) {
			deadlines = append(deadlines, next)
			if len(deadlines) == 2 {
				cancel()
			}
		})
		require.Equal(t, []time.Time{start.Add(3500 * time.Millisecond), start.Add(4 * time.Second)}, deadlines)
	})
}
