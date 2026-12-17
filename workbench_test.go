package main

import (
	"bytes"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/xpzouying/xiaohongshu-mcp/internal/monitor"
)

func TestMonitorIntervalSettings(t *testing.T) {
	s := NewAppServer(NewXiaohongshuService(), "")
	store, err := monitor.Open(":memory:")
	require.NoError(t, err)
	defer store.Close()
	s.monitor = store
	router := setupRoutes(s)
	for _, tc := range []struct {
		body            string
		status, seconds int
	}{
		{`{"minutes":7}`, 200, 420},
		{`{"seconds":9}`, 400, 420},
		{`{"seconds":0,"minutes":1}`, 400, 420},
		{`{"seconds":10}`, 200, 10},
		{`{"seconds":10,"enabled":true}`, 200, 10},
	} {
		req := httptest.NewRequest("POST", "http://localhost/api/v1/monitor/settings", strings.NewReader(tc.body))
		req.RemoteAddr = "127.0.0.1:123"
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		require.Equal(t, tc.status, w.Code, tc.body)
		state, err := store.Snapshot(monitor.Filter{})
		require.NoError(t, err)
		require.Equal(t, tc.seconds, state.Seconds)
	}
}

func TestWorkbenchRoutes(t *testing.T) {
	router := setupRoutes(NewAppServer(NewXiaohongshuService(), "secret"))
	for _, tc := range []struct {
		path, remote, origin, token string
		status                      int
	}{
		{"/", "127.0.0.1:123", "", "", 200},
		{"/web/app.js", "[::1]:123", "", "", 200},
		{"/", "192.0.2.10:123", "", "", 403},
		{"/api/v1/stats/creator?days=1", "127.0.0.1:123", "", "", 401},
		{"/api/v1/stats/creator?days=1", "127.0.0.1:123", "", "secret", 400},
		{"/api/v1/stats/note", "127.0.0.1:123", "https://example.org", "secret", 403},
		{"/api/v1/stats/note", "127.0.0.1:123", "", "secret", 400},
	} {
		req := httptest.NewRequest("GET", "http://localhost:18060"+tc.path, nil)
		req.RemoteAddr = tc.remote
		req.Header.Set("Origin", tc.origin)
		if tc.token != "" {
			req.Header.Set("Authorization", "Bearer "+tc.token)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		require.Equal(t, tc.status, w.Code, tc.path)
		if tc.path == "/" && tc.status == 200 {
			require.Contains(t, w.Body.String(), "/web/app.js")
		}
	}
}

func TestLocalPublishRejectsMismatchedMedia(t *testing.T) {
	router := setupRoutes(NewAppServer(NewXiaohongshuService(), ""))
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	require.NoError(t, form.WriteField("kind", "video"))
	require.NoError(t, form.WriteField("note", `{"title":"标题","content":"正文"}`))
	_, err := form.CreateFormFile("media", "example.jpg")
	require.NoError(t, err)
	require.NoError(t, form.Close())
	req := httptest.NewRequest("POST", "http://localhost/api/v1/publish/local", &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.RemoteAddr = "127.0.0.1:123"
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, 400, w.Code)
	require.Contains(t, w.Body.String(), "INVALID_MEDIA")
}
