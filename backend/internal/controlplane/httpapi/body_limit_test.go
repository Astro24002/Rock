package httpapi

import (
	"bytes"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestGlobalBodyLimit(t *testing.T) {
	const limit = 4 << 20
	for _, chunked := range []bool{true, false} {
		for _, size := range []int{42, limit, limit + 1} {
			r := gin.New()
			r.Use(requestIDMiddleware(), limitRequestBody)
			called := false
			r.POST("/", func(c *gin.Context) {
				called = true
				if n, err := io.Copy(io.Discard, c.Request.Body); err != nil || n != int64(size) {
					t.Fatalf("body replay: %d, %v", n, err)
				}
				c.Status(204)
			})
			req := httptest.NewRequest("POST", "/", bytes.NewReader(make([]byte, size)))
			if chunked {
				req.ContentLength = -1
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if (size <= limit && (!called || w.Code != 204)) || (size > limit && (called || w.Code != 413)) {
				t.Fatalf("chunked=%t size=%d status=%d called=%t", chunked, size, w.Code, called)
			}
		}
	}
}
