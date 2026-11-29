package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ReadWorker calls the controller's read route with the worker's path and query, and an
// offline worker's 503 is an error that says since when.
func TestReadWorkerCallsTheReadRoute(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.RequestURI()
		if strings.Contains(got, "/home/") {
			w.WriteHeader(http.StatusServiceUnavailable)
			w.Write([]byte(`{"worker":"home","error":"home is offline since 2026-11-28T14:05:00Z"}`))
			return
		}
		w.Write([]byte(`{"worker":"work","online":true,"status":200,"body":[{"id":3}]}`))
	}))
	defer srv.Close()
	c := &Client{base: srv.URL, http: srv.Client()}
	r, err := c.ReadWorker(context.Background(), "work", "/v1/lanes?workspace_id=1&repo_id=2")
	if err != nil || got != "/v1/cluster/workers/work/read/lanes?workspace_id=1&repo_id=2" || !r.Online || string(r.Body) != `[{"id":3}]` {
		t.Fatalf("read %s: %+v %v", got, r, err)
	}
	_, err = c.ReadWorker(context.Background(), "home", "/v1/decisions")
	var se *StatusError
	if !errors.As(err, &se) || se.Code != http.StatusServiceUnavailable || !strings.Contains(err.Error(), "offline since") {
		t.Fatalf("offline: %v", err)
	}
}
