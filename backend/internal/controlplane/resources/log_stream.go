package resources

import (
	"bufio"
	"context"
	"strings"
	"time"
)

// Kubernetes sends the initial tail and subsequent lines on the same request.
// Coalesce bursts so that identity and grant checks happen per batch, not per line.
func (c *connection) followLogs(ctx context.Context, path string, opts LogOptions, verify func() error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	body, err := c.openLogs(ctx, path, opts)
	if err != nil {
		return err
	}
	defer body.Close()
	limit := opts.maxBytes()
	lines := make(chan string)
	scanner := bufio.NewScanner(body)
	scanner.Buffer(nil, limit)
	go func() {
		defer close(lines)
		for scanner.Scan() {
			select {
			case lines <- scanner.Text():
			case <-ctx.Done():
				return
			}
		}
	}()

	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	var last time.Time
	var batch []string
	size := 0
	dropped, private := false, false
	flush := func() error {
		if err := verify(); err != nil {
			return err
		}
		if last.IsZero() {
			tick.Reset(time.Second)
		}
		last = time.Now()
		if len(batch) == 0 {
			return opts.Stream(&DiagnosticLog{})
		}
		data := redactLogs([]byte(strings.Join(batch, "\n")), c.token, opts.tail, limit)
		data.Truncated = data.Truncated || dropped
		batch, size, dropped = nil, 0, false
		return opts.Stream(data)
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
			if len(batch) > 0 || time.Since(last) >= 5*time.Second {
				if err := flush(); err != nil {
					return err
				}
			}
		case line, ok := <-lines:
			if !ok {
				if scanner.Err() != nil {
					return ErrUnavailable
				}
				if len(batch) > 0 || last.IsZero() {
					return flush()
				}
				return nil
			}
			if strings.HasPrefix(line, "unable to retrieve container logs for ") {
				return ErrLogPending
			}
			// PEM blocks can span multiple flushes. Never release their continuation lines.
			if private || strings.Contains(strings.ToUpper(line), "PRIVATE KEY-----") {
				private = !strings.Contains(strings.ToUpper(line), "-----END ")
				line = "[redacted]"
			}
			batch = append(batch, line)
			size += len(line) + 1
			for len(batch) > opts.tail || size > limit {
				size -= len(batch[0]) + 1
				batch[0] = ""
				batch = batch[1:]
				dropped = true
			}
		}
	}
}
