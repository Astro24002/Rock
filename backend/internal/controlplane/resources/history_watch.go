package resources

import (
	"bufio"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/task"
)

func (h *History) Run(ctx context.Context, watchReport, cleanupReport task.Report) {
	const refreshPeriod = 15 * time.Second
	start := time.Now()
	refresh := time.NewTicker(refreshPeriod)
	cleanup := time.NewTicker(time.Hour)
	defer refresh.Stop()
	defer cleanup.Stop()
	var wg sync.WaitGroup
	type watchGroup struct {
		stop    context.CancelFunc
		streams []*historyStream
	}
	workers := map[uuid.UUID]*watchGroup{}
	defer func() {
		for _, group := range workers {
			group.stop()
		}
		wg.Wait()
	}()
	prune := func(tick time.Time) {
		next := task.Next(tick, time.Hour)
		err := h.Store.PruneHistory(ctx, time.Now().UTC())
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			slog.Error("resource history cleanup failed")
		}
		cleanupReport(next, err)
	}
	reconcile := func(tick time.Time) {
		if ctx.Err() != nil {
			return
		}
		next := task.Next(tick, refreshPeriod)
		if h.Vault == nil {
			watchReport(next, ErrUnavailable)
			return
		}
		grants, err := h.Store.NamespaceGrants(ctx, uuid.Nil)
		if err != nil {
			grants = nil
			slog.Warn("resource history grants unavailable")
		}
		active := map[uuid.UUID]bool{}
		for _, g := range grants {
			if g.Revision == uuid.Nil || g.Team == uuid.Nil || g.UID == uuid.Nil || !namespaceName.MatchString(g.Namespace) {
				continue
			}
			active[g.Revision] = true
			if workers[g.Revision] != nil {
				continue
			}
			worker, stop := context.WithCancel(ctx)
			group := &watchGroup{stop: stop}
			workers[g.Revision] = group
			for _, k := range resourceKinds {
				if historyGroup(k.path) != "" {
					w := &historyStream{History: h, grant: g, kind: k.path, path: historyGroup(k.path) + "/namespaces/" + g.Namespace + "/" + k.path, digests: map[uuid.UUID]string{}}
					group.streams = append(group.streams, w)
					wg.Go(func() { w.observe(worker) })
				}
			}
		}
		for id, group := range workers {
			if !active[id] {
				group.stop()
				delete(workers, id)
				continue
			}
			// One report per reconciliation, even if several streams are retrying.
			for _, stream := range group.streams {
				if stream.failed.Load() {
					err = ErrUnavailable
					break
				}
			}
		}
		if ctx.Err() == nil {
			watchReport(next, err)
		}
	}
	prune(start)
	reconcile(start)
	for {
		select {
		case <-ctx.Done():
			return
		case tick := <-refresh.C:
			reconcile(tick)
		case tick := <-cleanup.C:
			prune(tick)
		}
	}
}

type historyStream struct {
	*History
	grant          Grant
	kind, path, rv string
	digests        map[uuid.UUID]string
	failed         atomic.Bool
}

func (w *historyStream) observe(ctx context.Context) {
	delay := time.Second
	for ctx.Err() == nil {
		started := time.Now()
		err := w.cycle(ctx)
		if ctx.Err() != nil {
			return
		}
		if err == nil && time.Since(started) > 10*time.Second {
			delay = time.Second
			continue
		}
		w.failed.Store(true)
		if err == ErrChanged || err == ErrRBAC {
			w.rv = ""
		}
		if delay == time.Second || delay == time.Minute {
			slog.Warn("resource history stream interrupted", "namespace", w.grant.Namespace, "kind", w.kind, "relist", w.rv == "")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, time.Minute)
	}
}

func (w *historyStream) cycle(ctx context.Context) error {
	c, err := w.Reader.connect(w.grant.Namespace)
	if err != nil {
		return err
	}
	defer c.client.CloseIdleConnections()
	defer clear(c.token)
	if err := c.verify(ctx, w.grant.Namespace, w.grant.UID); err != nil {
		return err
	}
	if w.rv == "" {
		if err := w.list(ctx, c); err != nil {
			return err
		}
	}
	client := *c.client
	client.Timeout = 100 * time.Second
	req, err := http.NewRequestWithContext(ctx, "GET", c.endpoint+w.path+"?watch=true&allowWatchBookmarks=true&timeoutSeconds=90&resourceVersion="+url.QueryEscape(w.rv), nil)
	if err != nil {
		return ErrUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+string(c.token))
	req.Header.Set("Accept", "application/json")
	if w.kind == "secrets" || w.kind == "pods" {
		req.Header.Set("Accept", "application/json;as=PartialObjectMetadata;g=meta.k8s.io;v=v1")
	}
	res, err := client.Do(req)
	if err != nil {
		return ErrUnavailable
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 410, 404:
		return ErrChanged
	case 401, 403:
		return ErrRBAC
	case 200:
		w.failed.Store(false)
	default:
		return ErrUnavailable
	}
	stream := bufio.NewScanner(res.Body)
	stream.Buffer(nil, 8<<20)
	for stream.Scan() {
		var event struct {
			Type   string
			Object json.RawMessage
		}
		if json.Unmarshal(stream.Bytes(), &event) != nil {
			return ErrChanged
		}
		switch event.Type {
		case "BOOKMARK":
			var mark struct {
				Metadata struct{ ResourceVersion string }
			}
			if json.Unmarshal(event.Object, &mark) != nil || mark.Metadata.ResourceVersion == "" {
				return ErrChanged
			}
			w.rv = mark.Metadata.ResourceVersion
		case "ADDED", "MODIFIED", "DELETED":
			s, data, err := snapshot(w.grant, w.kind, event.Type, event.Object)
			if err != nil {
				return err
			}
			if event.Type == "DELETED" || w.digests[s.UID] != s.Digest {
				if err := c.verify(ctx, w.grant.Namespace, w.grant.UID); err != nil {
					return err
				}
				if event.Type == "DELETED" {
					if err := w.Store.RemoveObject(ctx, w.grant, w.kind, s.UID, s.ObservedAt); err != nil {
						return err
					}
					delete(w.digests, s.UID)
				} else if err := w.record(ctx, s, data); err != nil {
					return err
				}
			}
			w.rv = s.ResourceVersion
		default:
			return ErrChanged
		}
	}
	if stream.Err() != nil {
		return ErrChanged
	}
	return nil
}

func (w *historyStream) record(ctx context.Context, s Snapshot, data []byte) error {
	if err := w.seal(&s, data); err != nil {
		return err
	}
	if err := w.Store.Capture(ctx, w.grant, s); err != nil {
		return err
	}
	w.digests[s.UID] = s.Digest
	return nil
}

func (w *historyStream) list(ctx context.Context, c *connection) error {
	accept := "application/json"
	if w.kind == "secrets" || w.kind == "pods" {
		accept = metadataList
	}
	limit := "50"
	if w.kind == "configmaps" {
		limit = "4"
	}
	seen := map[uuid.UUID]bool{}
	var cursor, rv string
	for {
		var page struct {
			Kind, APIVersion string
			Metadata         struct{ ResourceVersion, Continue string }
			Items            json.RawMessage
		}
		q := url.Values{"limit": {limit}}
		if cursor != "" {
			q.Set("continue", cursor)
		}
		if err := c.get(ctx, w.path+"?"+q.Encode(), accept, &page); err != nil {
			return err
		}
		// K3s can serialize an empty PartialObjectMetadataList with explicit
		// null. A missing items field must never authorize MarkMissing.
		var items []json.RawMessage
		emptyMetadata := accept == metadataList && page.Kind == "PartialObjectMetadataList" && page.APIVersion == "meta.k8s.io/v1" && string(page.Items) == "null"
		if !emptyMetadata && (json.Unmarshal(page.Items, &items) != nil || items == nil) {
			return ErrChanged
		}
		if page.Metadata.ResourceVersion == "" || (rv != "" && rv != page.Metadata.ResourceVersion) {
			return ErrChanged
		}
		rv = page.Metadata.ResourceVersion
		if err := c.verify(ctx, w.grant.Namespace, w.grant.UID); err != nil {
			return err
		}
		for _, raw := range items {
			s, data, err := snapshot(w.grant, w.kind, "LIST", raw)
			if err != nil {
				return err
			}
			seen[s.UID] = true
			if w.digests[s.UID] != s.Digest {
				if err := w.record(ctx, s, data); err != nil {
					return err
				}
			}
		}
		if page.Metadata.Continue == "" {
			break
		}
		if cursor == page.Metadata.Continue {
			return ErrChanged
		}
		cursor = page.Metadata.Continue
	}
	// Only a complete consistent list can prove an object was removed while offline.
	if err := w.Store.MarkMissing(ctx, w.grant, w.kind, seen, time.Now().UTC()); err != nil {
		return err
	}
	for uid := range w.digests {
		if !seen[uid] {
			delete(w.digests, uid)
		}
	}
	w.rv = rv
	return nil
}
