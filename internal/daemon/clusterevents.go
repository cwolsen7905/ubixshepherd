package daemon

import (
	"context"
	"encoding/json"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/store"
	"github.com/ubixsys/ubixshepherd/internal/waiting"
	"github.com/ubixsys/ubixshepherd/internal/workspace"
)

// Events up the link (docs/cluster.md, "A worker's events at the controller"), while it is
// linked. A worker that names CapEvents, linked to a controller whose hello names it too,
// sends its new feed items of the kinds below in events frames, from the controller's
// cursor (the hello's FeedAfter), and its open decisions, requests and lanes in waiting
// frames whenever they change. The controller files each feed item once, by the worker
// and the item's own id, in the worker's tenant's feed; it keeps the waiting items with
// the link, for its Waiting on you, and the lanes in its store, for routing.

var (
	// linkEventsEvery is how often a worker looks for new events to send.
	linkEventsEvery = 250 * time.Millisecond
)

// linkEventKinds are the feed items a worker sends up: run outcomes, decisions, requests,
// gate results, and lanes opening and closing.
var linkEventKinds = map[string]bool{
	store.FeedRunEnded: true, store.FeedRunPassed: true, store.FeedRunFailed: true,
	store.FeedRunInterrupted: true, store.FeedRunQuota: true,
	store.FeedDecision: true, store.FeedDecisionAnswer: true,
	store.FeedRequest: true, store.FeedRequestStuck: true, store.FeedRequestReplied: true, store.FeedRequestFailed: true,
	store.FeedGate:       true,
	store.FeedLaneOpened: true, store.FeedLaneClosed: true,
}

// sendEvents is the worker's side: until ctx ends, it sends what is new after the
// controller's cursor (after; 0 starts from now), and its waiting items and lanes when
// they change.
func (s *Server) sendEvents(ctx context.Context, conn *websocket.Conn, after int64) {
	st := s.Store.ForTenant(store.DefaultTenantID)
	if after == 0 {
		after, _ = st.LastFeed(ctx)
	}
	var sent []byte
	t := time.NewTicker(linkEventsEvery)
	defer t.Stop()
	for {
		next, ok := s.sendFeed(ctx, conn, st, after)
		if !ok {
			return
		}
		after = next
		if w, err := s.waitingFrame(ctx, st); err != nil {
			s.Log.Debug("read this worker's waiting items for the controller", "err", err)
		} else if b, _ := json.Marshal(w); string(b) != string(sent) {
			if writeFrame(ctx, conn, w) != nil {
				return
			}
			sent = b
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// sendFeed sends the feed items after after, in frames of api.MaxEventItems, and returns
// the id it got to. ok is false when the link failed.
func (s *Server) sendFeed(ctx context.Context, conn *websocket.Conn, st store.Store, after int64) (int64, bool) {
	for {
		items, err := st.Feed(ctx, after, 200)
		if err != nil || len(items) == 0 {
			return after, ctx.Err() == nil
		}
		var batch []api.LinkFeedItem
		last := after
		for _, it := range items {
			if linkEventKinds[it.Kind] {
				text := cut(it.Text, api.MaxEventText)
				batch = append(batch, api.LinkFeedItem{ID: it.ID, Kind: it.Kind, Text: text, Created: it.Created})
			}
			last = it.ID
			if len(batch) == api.MaxEventItems {
				break
			}
		}
		if len(batch) > 0 {
			if writeFrame(ctx, conn, api.LinkFrame{Type: api.FrameEvents, Feed: batch}) != nil {
				return after, false
			}
		}
		after = last
		if len(items) < 200 && len(batch) < api.MaxEventItems {
			return after, true
		}
	}
}

// waitingFrame is the worker's open decisions and requests that wait on the person, and
// its open lanes, as a waiting frame.
func (s *Server) waitingFrame(ctx context.Context, st store.Store) (api.LinkFrame, error) {
	f := api.LinkFrame{Type: api.FrameWaiting, WaitingItems: []api.WaitingItem{}, Lanes: []api.LinkLane{}}
	w, err := waiting.Collect(ctx, st, s.LiveConfig(), 0)
	if err != nil {
		return f, err
	}
	for _, it := range w.Items {
		if (it.Kind == api.WaitingDecision || it.Kind == api.WaitingRequest) && len(f.WaitingItems) < api.MaxWaitingItems {
			it.Title = cut(it.Title, api.MaxEventText)
			it.Detail = cut(it.Detail, api.MaxEventText)
			f.WaitingItems = append(f.WaitingItems, it)
		}
	}
	wss, err := st.Workspaces(ctx)
	if err != nil {
		return f, err
	}
	for _, ws := range wss {
		rs, err := st.Repos(ctx, ws.ID)
		if err != nil {
			return f, err
		}
		for _, r := range rs {
			ls, err := st.Lanes(ctx, r.ID)
			if err != nil {
				return f, err
			}
			for _, l := range ls {
				if l.State == store.LaneOpen && len(f.Lanes) < api.MaxLinkLanes {
					f.Lanes = append(f.Lanes, api.LinkLane{ID: l.ID, Name: l.Name, Origin: workspace.NormalizeRemote(r.Remote)})
				}
			}
		}
	}
	return f, nil
}

func cut(s string, n int) string {
	if len(s) > n {
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		return s[:n]
	}
	return s
}

// The controller's side.

// takeEvents files what a worker's events or waiting frame says, for a worker that named
// CapEvents: feed items in its tenant's feed, once each; waiting items with its link; its
// lanes in the store.
func (s *Server) takeEvents(ctx context.Context, ms store.WorkerStore, name string, l *liveLink, f api.LinkFrame) {
	if !slices.Contains(l.caps, api.CapEvents) {
		return
	}
	tenant := s.workerTenant(ctx, name)
	switch f.Type {
	case api.FrameEvents:
		items := make([]store.WorkerFeedItem, 0, len(f.Feed))
		for _, it := range f.Feed[:min(len(f.Feed), api.MaxEventItems)] {
			if !linkEventKinds[it.Kind] {
				continue
			}
			items = append(items, store.WorkerFeedItem{Seq: it.ID, Kind: it.Kind, Text: "on " + name + ": " + cut(it.Text, api.MaxEventText), Created: it.Created})
		}
		if _, err := ms.FileWorkerFeed(ctx, name, tenant, items); err != nil {
			s.Log.Error("file a worker's events", "worker", name, "err", err)
		}
	case api.FrameWaiting:
		items := make([]api.WaitingItem, 0, min(len(f.WaitingItems), api.MaxWaitingItems))
		for _, it := range f.WaitingItems[:min(len(f.WaitingItems), api.MaxWaitingItems)] {
			if it.Kind != api.WaitingDecision && it.Kind != api.WaitingRequest {
				continue
			}
			it.Worker = name
			it.Title = cut(it.Title, api.MaxEventText)
			it.Detail = cut(it.Detail, api.MaxEventText)
			items = append(items, it)
		}
		lanes := f.Lanes[:min(len(f.Lanes), api.MaxLinkLanes)]
		s.cluster.mu.Lock()
		l.items = items
		s.cluster.mu.Unlock()
		ws := make([]store.WorkerLane, 0, len(lanes))
		for _, ln := range lanes {
			ws = append(ws, store.WorkerLane{ID: ln.ID, Name: ln.Name, Origin: ln.Origin})
		}
		if err := ms.PutWorkerLanes(ctx, name, tenant, ws); err != nil {
			s.Log.Error("record a worker's lanes", "worker", name, "err", err)
		}
	}
}

// feedAfter is the controller's cursor for a worker, for its hello.
func (s *Server) feedAfter(ctx context.Context, ms store.WorkerStore, name string) int64 {
	after, err := ms.WorkerFeedAfter(ctx, name)
	if err != nil {
		s.Log.Warn("read a worker's event cursor", "worker", name, "err", err)
	}
	return after
}

// workerWaiting are the waiting items of the tenant's online workers, each naming its
// worker.
func (s *Server) workerWaiting(ctx context.Context, tenant int64) []api.WaitingItem {
	if !s.LiveConfig().Cluster.IsController() {
		return nil
	}
	var names []string
	s.cluster.mu.Lock()
	for name := range s.cluster.links {
		names = append(names, name)
	}
	s.cluster.mu.Unlock()
	var out []api.WaitingItem
	for _, name := range names {
		if s.workerTenant(ctx, name) != tenantOrDefault(tenant) {
			continue
		}
		s.cluster.mu.Lock()
		if l := s.cluster.links[name]; l != nil {
			out = append(out, l.items...)
		}
		s.cluster.mu.Unlock()
	}
	return out
}

// storedLanes are the tenant's workers' lanes the store records, nil for none or on a
// daemon that keeps none.
func (s *Server) storedLanes(ctx context.Context, tenant int64) []store.WorkerLane {
	ms := s.workerStore()
	if ms == nil || !s.LiveConfig().Cluster.IsController() {
		return nil
	}
	ls, err := ms.WorkerLanes(ctx, tenantOrDefault(tenant))
	if err != nil {
		s.Log.Warn("read the workers' lanes", "err", err)
	}
	return ls
}
