package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ubixsys/ubixshepherd/internal/dispatch"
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

// With Worker set, a read goes to the controller's read route and an action to its act
// route, and the worker's own answer comes back; a worker that takes no actions is an
// error that says so; the cluster's own routes stay the controller's.
func TestClientThroughAWorker(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.RequestURI())
		switch {
		case strings.HasPrefix(r.URL.Path, "/v1/cluster/workers/work/read/"):
			w.Write([]byte(`{"worker":"work","online":true,"status":200,"body":[{"id":4,"state":"succeeded"}]}`))
		case strings.HasPrefix(r.URL.Path, "/v1/cluster/workers/work/act/"):
			w.Write([]byte(`{"worker":"work","online":true,"status":200,"body":{"id":9}}`))
		case strings.HasPrefix(r.URL.Path, "/v1/cluster/workers/old/"):
			w.WriteHeader(http.StatusNotImplemented)
			w.Write([]byte(`{"worker":"old","online":true,"unsupported":true,"note":"old runs 0.9.0","error":"old runs 0.9.0"}`))
		default:
			w.Write([]byte(`{"role":"controller"}`))
		}
	}))
	defer srv.Close()
	c := &Client{base: srv.URL, http: srv.Client(), Worker: "work"}
	ctx := context.Background()
	runs, err := c.Runs(ctx, 3, "", 20)
	if err != nil || len(runs) != 1 || runs[0].ID != 4 {
		t.Fatalf("runs through the worker: %+v %v", runs, err)
	}
	if err := c.StopRun(ctx, 9); err != nil {
		t.Fatalf("stop through the worker: %v", err)
	}
	if cl, err := c.Cluster(ctx); err != nil || cl.Role != "controller" {
		t.Fatalf("the cluster read: %+v %v", cl, err)
	}
	want := []string{"GET /v1/cluster/workers/work/read/runs?lane_id=3&state=&limit=20", "POST /v1/cluster/workers/work/act/runs/9/stop", "GET /v1/cluster"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls:\n%s", strings.Join(got, "\n"))
	}
	c.Worker = "old"
	if err := c.StopRun(ctx, 9); err == nil || !strings.Contains(err.Error(), "0.9.0") {
		t.Fatalf("an old worker: %v", err)
	}
}

// Through a worker, each action carries a key of the command line's ActKey and its
// number, a read none, and an action that times out says how to run it again with the
// same keys.
func TestActionsThroughAWorkerCarryKeys(t *testing.T) {
	var keys []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys = append(keys, r.Method+" "+r.Header.Get("Idempotency-Key"))
		switch {
		case strings.HasSuffix(r.URL.Path, "/act/runs"):
			w.WriteHeader(http.StatusGatewayTimeout)
			w.Write([]byte(`{"worker":"work","online":true,"error":"work did not answer within 10s"}`))
		case strings.Contains(r.URL.Path, "/act/"):
			w.Write([]byte(`{"worker":"work","online":true,"status":200,"body":{}}`))
		default:
			w.Write([]byte(`{"worker":"work","online":true,"status":200,"body":[]}`))
		}
	}))
	defer srv.Close()
	hint := "shepherd --idempotency-key k1 --worker work lane run feat-x --agent claude 'the task'"
	c := &Client{base: srv.URL, http: srv.Client(), Worker: "work", ActKey: "k1", RetryHint: hint}
	ctx := context.Background()
	if err := c.StopRun(ctx, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Decisions(ctx, ""); err != nil {
		t.Fatal(err)
	}
	_, err := c.StartRun(ctx, dispatch.StartRequest{LaneID: 1, Agent: "claude", Prompt: "the task"})
	if err == nil || !strings.Contains(err.Error(), "key k1.2") || !strings.Contains(err.Error(), hint) || !strings.Contains(err.Error(), "at most once") {
		t.Fatalf("a timed-out action: %v", err)
	}
	if want := "POST k1.1\nGET \nPOST k1.2"; strings.Join(keys, "\n") != want {
		t.Fatalf("keys sent:\n%s", strings.Join(keys, "\n"))
	}
}

// A ship, which waits as long as a gate, goes through the worker too, numbered on from
// the client's other actions, and a close after it keeps counting.
func TestShipThroughAWorkerKeepsItsKey(t *testing.T) {
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent = append(sent, r.URL.Path+" "+r.Header.Get("Idempotency-Key"))
		w.Write([]byte(`{"worker":"work","online":true,"status":200,"body":{}}`))
	}))
	defer srv.Close()
	c := &Client{base: srv.URL, http: srv.Client(), Worker: "work", ActKey: "k1"}
	ctx := context.Background()
	if err := c.StopRun(ctx, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ShipLane(ctx, 4); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CloseLane(ctx, 4, false); err != nil {
		t.Fatal(err)
	}
	want := "/v1/cluster/workers/work/act/runs/3/stop k1.1\n/v1/cluster/workers/work/act/lanes/4/ship k1.2\n/v1/cluster/workers/work/act/lanes/4/close k1.3"
	if got := strings.Join(sent, "\n"); got != want {
		t.Fatalf("sent:\n%s", got)
	}
}
