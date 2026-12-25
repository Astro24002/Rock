// Package task schedules controller cycles without depending on their stores.
package task

import (
	"context"
	"time"
)

type Report func(next time.Time, err error)

// Next accounts for ticker intervals dropped while a previous cycle was busy.
// Calculate it when receiving the tick, before starting the next batch.
func Next(tick time.Time, period time.Duration) time.Time {
	return tick.Add((time.Since(tick)/period + 1) * period).UTC()
}

// Poll runs immediately and then on a fixed schedule. A non-nil result
// (including an empty queue) ends the batch, not the polling loop.
func Poll(ctx context.Context, period time.Duration, limit int, once func(context.Context) error, report Report) {
	tick := time.Now()
	ticker := time.NewTicker(period)
	defer ticker.Stop()
	for ctx.Err() == nil {
		next := Next(tick, period)
		var err error
		for range limit {
			if err = once(ctx); err != nil || ctx.Err() != nil {
				break
			}
		}
		if ctx.Err() != nil {
			return
		}
		// When this batch itself ran long, the next poll is already due.
		if now := time.Now().UTC(); next.Before(now) {
			next = now
		}
		report(next, err)
		select {
		case <-ctx.Done():
			return
		case tick = <-ticker.C:
		}
	}
}
