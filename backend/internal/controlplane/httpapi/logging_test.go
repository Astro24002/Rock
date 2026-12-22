package httpapi

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRequestLogs(t *testing.T) {
	var out bytes.Buffer
	var threshold slog.LevelVar
	log := slog.New(slog.NewJSONHandler(&out, &slog.HandlerOptions{Level: &threshold}))
	r := gin.New()
	r.Use(requestIDMiddleware(), accessLogMiddleware(log), recoveryMiddleware())
	r.GET("/v1/teams/:id", func(c *gin.Context) { c.String(200, "private-response") })
	r.GET("/healthz", func(c *gin.Context) { c.Status(200) })
	r.GET("/readyz", func(c *gin.Context) { writeError(c, 503, "NOT_READY", "private-message") })
	r.GET("/panic", func(c *gin.Context) { panic("private-panic") })
	r.GET("/stream", func(c *gin.Context) { c.String(200, "partial"); panic("private-panic") })
	for _, tc := range []struct {
		path, route, level, code string
		threshold                slog.Level
	}{
		{"/healthz", "", "", "", slog.LevelInfo},
		{"/healthz", "/healthz", "DEBUG", "", slog.LevelDebug},
		{"/v1/teams/private-team", "/v1/teams/:id", "INFO", "", slog.LevelInfo},
		{"/private-path", "unmatched", "WARN", "", slog.LevelWarn},
		{"/private-path", "", "", "", slog.LevelError},
		{"/readyz", "/readyz", "ERROR", "NOT_READY", slog.LevelInfo},
		{"/panic", "/panic", "ERROR", "PANIC", slog.LevelError},
		{"/stream", "/stream", "ERROR", "PANIC", slog.LevelInfo},
	} {
		threshold.Set(tc.threshold)
		out.Reset()
		req := httptest.NewRequest("GET", tc.path+"?key=private-query", strings.NewReader("private-body"))
		req.Header.Set("Authorization", "Bearer private-token")
		req.Header.Set("Cookie", "rock_session=private-cookie")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if tc.level == "" {
			require.Empty(t, out.String())
			continue
		}
		require.NotContains(t, out.String(), "private")
		var entry map[string]any
		require.NoError(t, json.Unmarshal(out.Bytes(), &entry))
		_, err := time.Parse(time.RFC3339Nano, entry["time"].(string))
		require.NoError(t, err)
		require.Equal(t, tc.route, entry["route"])
		require.Equal(t, tc.level, entry["level"])
		require.EqualValues(t, w.Code, entry["status"])
		require.Contains(t, entry, "duration_ms")
		require.Equal(t, w.Header().Get(headerRequestID), entry["request_id"])
		require.Equal(t, w.Header().Get(headerTraceID), entry["trace_id"])
		if tc.code != "" {
			require.Equal(t, tc.code, entry["error_code"])
		}
	}
}
