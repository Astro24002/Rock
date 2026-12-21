package workspaceruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestGitConfigUsesExecStdinAndClosesInputBeforeWaiting(t *testing.T) {
	const config = "[http]\nextraHeader = test-secret-over-stdin\n"
	var finished atomic.Bool
	result := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.45/containers/helper/exec":
			data, _ := io.ReadAll(r.Body)
			if strings.Contains(string(data), config) || strings.Contains(string(data), "test-secret-over-stdin") {
				t.Error("secret must not enter exec arguments")
			}
			_, _ = io.WriteString(w, `{"Id":"delivery"}`)
		case "/v1.45/exec/delivery/start":
			_, _ = io.Copy(io.Discard, r.Body)
			conn, buffer, err := w.(http.Hijacker).Hijack()
			if err != nil {
				result <- err
				return
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
			_, _ = fmt.Fprint(buffer, "HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
			_ = buffer.Flush()
			data := make([]byte, len(config))
			if _, err = io.ReadFull(buffer, data); err != nil {
				result <- err
				return
			}
			if string(data) != config {
				result <- fmt.Errorf("unexpected stdin payload")
				return
			}
			var last [1]byte
			if _, err = buffer.Read(last[:]); err != io.EOF {
				result <- fmt.Errorf("exec stdin must reach EOF: %v", err)
				return
			}
			finished.Store(true)
			result <- nil
		case "/v1.45/exec/delivery/json":
			_ = json.NewEncoder(w).Encode(map[string]any{"Running": !finished.Load(), "ExitCode": 0})
		default:
			t.Errorf("unexpected Docker path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
	}}
	defer transport.CloseIdleConnections()
	d := &Docker{client: &http.Client{Transport: transport}}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	require.NoError(t, d.deliverGitConfig(ctx, "helper", []byte(config)))
	require.NoError(t, <-result)
}
