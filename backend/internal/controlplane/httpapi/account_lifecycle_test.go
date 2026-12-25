package httpapi

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAccountLifecycleMissingRepository(t *testing.T) {
	router := gin.New()
	registerAccountLifecycle(router.Group("/v1/admin"), router.Group("/v1"), handlers{})
	for _, path := range []string{"/v1/admin/users/invalid", "/v1/me/sessions"} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest("GET", path, nil))
		require.Equal(t, 503, response.Code)
		require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	}
}
