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

// feedEpochKey is the setting that names this worker's feed epoch (api.LinkFrame).
const feedEpochKey = "cluster.feed_epoch"

// feedEpoch is this worker's feed epoch, made when its store has none: a new store has a
// new one.
func (s *Server) feedEpoch(ctx context.Context) string {
	st := s.Store.ForTenant(store.DefaultTenantID)
	if e, err := st.Setting(ctx, feedEpochKey); err == nil && e != "" {
		return e
	}
	return s.newFeedEpoch(ctx)
}

// newFeedEpoch starts a new feed epoch, for a store whose ids went back.
func (s *Server) newFeedEpoch(ctx context.Context) string {
	e := newUUID()
	if err := s.Store.ForTenant(store.DefaultTenantID).SetSetting(ctx, feedEpochKey, e); err != nil {
		s.Log.Warn("record this worker's feed epoch", "err", err)
	}
	return e
}

// sendEvents is the worker's side: until ctx ends, it sends what is new after the
// controller's cursor for its epoch (after: -1 from now, 0 all of it), and its waiting
// items and lanes when they change. A cursor past this worker's own last feed id means its
// ids went back (a store restored or replaced): it starts a new epoch and sends all of it,
// so its new items are not taken for ones the controller has.
func (s *Server) sendEvents(ctx context.Context, conn *websocket.Conn, after int64, epoch string) {
	st := s.Store.ForTenant(store.DefaultTenantID)
	last, _ := st.LastFeed(ctx)
	switch {
	case after < 0:
		after = last
	case after > last:
		epoch, after = s.newFeedEpoch(ctx), 0
		s.Log.Info("the controller has more of this worker's feed than it does: a new feed epoch", "epoch", epoch)
	}
	var sent []byte
	t := time.NewTicker(linkEventsEvery)
	defer t.Stop()
	for {
		next, ok := s.sendFeed(ctx, conn, st, after, epoch)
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

// sendFeed sends the feed items after after, in events frames of the epoch, and returns
// the id it got to. ok is false when the link failed.
func (s *Server) sendFeed(ctx context.Context, conn *websocket.Conn, st store.Store, after int64, epoch string) (int64, bool) {
	for {
		items, err := st.Feed(ctx, after, 200)
		if err != nil || len(items) == 0 {
			return after, ctx.Err() == nil
		}
		f, last, full := eventsFrame(items, after, epoch)
		if len(f.Feed) > 0 {
			if writeFrame(ctx, conn, f) != nil {
				return after, false
			}
		}
		after = last
		if len(items) < 200 && !full {
			return after, true
		}
	}
}

// eventsFrame is the events frame for feed items read after after: the kinds that go up,
// as many as fit (api.MaxEventItems, api.MaxEventFrame), and the id it got to, so the
// rest go in the next frame. full says it stopped for room.
func eventsFrame(items []store.FeedItem, after int64, epoch string) (f api.LinkFrame, last int64, full bool) {
	f = api.LinkFrame{Type: api.FrameEvents, FeedEpoch: epoch}
	last = after
	for _, it := range items {
		if linkEventKinds[it.Kind] {
			if len(f.Feed) == api.MaxEventItems {
				return f, last, true
			}
			f.Feed = append(f.Feed, api.LinkFeedItem{ID: it.ID, Kind: cut(it.Kind, 64), Text: cut(it.Text, api.MaxEventText), Created: it.Created})
			if frameSize(f) > api.MaxEventFrame {
				f.Feed = f.Feed[:len(f.Feed)-1]
				return f, last, true
			}
		}
		last = it.ID
	}
	return f, last, false
}

func frameSize(f api.LinkFrame) int {
	b, _ := json.Marshal(f)
	return len(b)
}

// fitWaiting cuts a waiting frame to api.MaxEventFrame, leaving out trailing lanes and
// items, from whichever list is longer, and counting them.
func fitWaiting(f *api.LinkFrame) {
	for frameSize(*f) > api.MaxEventFrame && (len(f.Lanes) > 0 || len(f.WaitingItems) > 0) {
		if len(f.Lanes) >= len(f.WaitingItems) {
			f.Lanes = f.Lanes[:len(f.Lanes)-1]
			f.LanesTruncated++
		} else {
			f.WaitingItems = f.WaitingItems[:len(f.WaitingItems)-1]
			f.WaitingTruncated++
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
		if it.Kind != api.WaitingDecision && it.Kind != api.WaitingRequest {
			continue
		}
		if len(f.WaitingItems) == api.MaxWaitingItems {
			f.WaitingTruncated++
			continue
		}
		f.WaitingItems = append(f.WaitingItems, cutItem(it))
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
				switch {
				case l.State != store.LaneOpen:
				case len(f.Lanes) == api.MaxLinkLanes:
					f.LanesTruncated++
				default:
					f.Lanes = append(f.Lanes, api.LinkLane{ID: l.ID, Name: cut(l.Name, api.MaxLaneText), Origin: cut(workspace.NormalizeRemote(r.Remote), api.MaxLaneText)})
				}
			}
		}
	}
	fitWaiting(&f)
	return f, nil
}

// cutItem is a waiting item with every text cut to api.MaxEventText.
func cutItem(it api.WaitingItem) api.WaitingItem {
	for _, p := range []*string{&it.Title, &it.Detail, &it.Repo, &it.Lane, &it.Kind, &it.Action} {
		*p = cut(*p, api.MaxEventText)
	}
	return it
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
		if f.FeedEpoch == "" {
			return
		}
		if _, err := ms.FileWorkerFeed(ctx, name, feedSource(l.daemonID, f.FeedEpoch), tenant, items); err != nil {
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
		l.itemsTrunc = f.WaitingTruncated + max(len(f.WaitingItems)-api.MaxWaitingItems, 0)
		l.lanesTrunc = f.LanesTruncated + max(len(f.Lanes)-api.MaxLinkLanes, 0)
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

// feedSource is what a worker's feed ids are counted in: its daemon id and feed epoch.
// A reinstalled worker (a new daemon id) or a new store (a new epoch) is a new source.
func feedSource(daemonID, epoch string) string { return daemonID + "/" + epoch }

// feedAfter is the controller's cursor for a worker's daemon id and feed epoch, for its
// hello: -1 when nothing was ever filed from the worker, so it starts from now.
func (s *Server) feedAfter(ctx context.Context, ms store.WorkerStore, name, daemonID, epoch string) int64 {
	after, known, err := ms.WorkerFeedAfter(ctx, name, feedSource(daemonID, epoch))
	if err != nil {
		s.Log.Warn("read a worker's event cursor", "worker", name, "err", err)
	}
	if !known {
		return -1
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
