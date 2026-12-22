package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestMemberBindingCORS(t *testing.T) {
	r := gin.New()
	r.Use(corsMiddleware())
	for _, method := range []string{"PATCH", "DELETE"} {
		req := httptest.NewRequest("OPTIONS", "/api/me/playback/bindings/server/user", nil)
		req.Header.Set("Access-Control-Request-Method", method)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusNoContent || !strings.Contains(w.Header().Get("Access-Control-Allow-Methods"), method) {
			t.Fatal(method, w.Code)
		}
	}
}
