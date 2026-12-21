package workspaceruntime

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestServiceProbeRequiresHealthyHTTPAndSSHBanner(t *testing.T) {
	var status atomic.Int32
	status.Store(http.StatusOK)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(int(status.Load())) }))
	defer server.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_, _ = fmt.Fprint(conn, "SSH-2.0-Test\r\n")
			conn.Close()
		}
	}()
	require.Equal(t, 0, ProbeServices(context.Background(), server.URL, listener.Addr().String()))
	status.Store(http.StatusServiceUnavailable)
	require.Equal(t, 1, ProbeServices(context.Background(), server.URL, listener.Addr().String()))
	listener.Close()
	require.Equal(t, 3, ProbeServices(context.Background(), server.URL, listener.Addr().String()))
}

func TestProbeRejectsRedirectAndNonSSHPort(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://example.com", http.StatusFound)
	}))
	defer server.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = fmt.Fprint(conn, "HTTP/1.1 200 OK\r\n")
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	require.Equal(t, 3, ProbeServices(ctx, server.URL, listener.Addr().String()))
}
