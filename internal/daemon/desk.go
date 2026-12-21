package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/attach"
	"github.com/ubixsys/ubixshepherd/internal/desk"
	"github.com/ubixsys/ubixshepherd/internal/dispatch"
	"github.com/ubixsys/ubixshepherd/internal/redact"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// heartbeat is how often a stream with nothing to say sends a comment, so proxies and
// SSH port forwards keep it open and a client sees the daemon is there. Tests shorten it.
var heartbeat = 15 * time.Second

// Stream limits: each subscriber holds a connection and a goroutine. Tests lower them.
var (
	maxDeskStreams = 16
	maxFeedStreams = 32
)

// background starts what the daemon runs besides answering requests, once: the feed
// watcher and the front desk. Close stops them.
func (s *Server) background() {
	s.bgOnce.Do(func() {
		s.quit = make(chan struct{})
		agent := s.DeskAgent
		if agent == nil {
			exe, _ := os.Executable()
			agent = desk.Claude{Shepherd: exe}
		}
		// The front desk is the default tenant's until each tenant has its own: every
		// read it makes (topics, next-up items, spend, its summaries) and every write is
		// through that tenant's view, and another tenant's workspace has no desk.
		st := s.Store.ForTenant(store.DefaultTenantID)
		s.desks = desk.NewManager(desk.Options{
			Store: st, Agent: agent, Tokens: s, Log: s.Log,
			Spend: func(ctx context.Context, sp store.Spend) error {
				if s.Runner != nil {
					return s.Runner.Spend(ctx, sp)
				}
				return st.AddSpend(ctx, store.Spend{Day: dispatch.Today(), Source: sp.Source, USD: sp.USD})
			},
			Model:  s.deskModel,
			Wake:   func() string { return s.LiveConfig().Desk.WakeMode() },
			Config: s.LiveConfig,
			Grace:  s.DeskGrace,
			SignIn: s.deskSignIn,
		})
		// A restart past a limit turns keep-going off before the desk's first turn.
		kg := s.KeepGoing()
		kg.EvaluateAll(context.Background())
		s.keepDone = make(chan struct{})
		go func() { defer close(s.keepDone); kg.run(s.quit) }()
		s.hub = newFeedHub(s)
		go s.sweepAttachmentsEvery(s.quit, time.Hour)
		s.deskStreams, s.feedStreams = newSlots(maxDeskStreams), newSlots(maxFeedStreams)
		s.bgDone = make(chan struct{})
		go func() { defer close(s.bgDone); s.hub.run(s.quit) }()
	})
}

// Close stops the front desk and the streams; the daemon's Run calls it on its way out.
func (s *Server) Close() {
	s.background()
	s.closeOnce.Do(func() {
		close(s.quit)
		<-s.bgDone
		<-s.keepDone
		s.desks.Close()
	})
}

// deskModel is the desk's model: the desk.model setting (shepherd chat's /model), else
// desk.model in config.yaml, else the agent's default.
func (s *Server) deskModel(ctx context.Context) string {
	if m, _ := s.db(ctx).Setting(ctx, "desk.model"); m != "" {
		return m
	}
	return s.LiveConfig().Desk.Model
}

// deskFor finds the desk of the workspace a request names, or the only one, answering
// the request itself when it cannot.
func (s *Server) deskFor(w http.ResponseWriter, r *http.Request, wsID int64) (*desk.Desk, bool) {
	if wsID == 0 {
		wsID, _ = strconv.ParseInt(r.URL.Query().Get("workspace_id"), 10, 64)
	}
	wss, err := s.db(r.Context()).Workspaces(r.Context())
	if err != nil {
		s.fail(w, err)
		return nil, false
	}
	var ws *store.Workspace
	for i := range wss {
		if wss[i].ID == wsID || (wsID == 0 && len(wss) == 1) {
			ws = &wss[i]
		}
	}
	switch {
	case ws == nil && wsID != 0:
		writeError(w, http.StatusNotFound, fmt.Errorf("no workspace %d", wsID))
		return nil, false
	case ws == nil && len(wss) == 0:
		writeError(w, http.StatusConflict, errors.New("no workspace yet: run shepherd init"))
		return nil, false
	case ws == nil:
		writeError(w, http.StatusBadRequest, fmt.Errorf("workspace_id is required: this daemon has %d workspaces", len(wss)))
		return nil, false
	}
	d, err := s.desks.For(*ws)
	if errors.Is(err, desk.ErrClosed) {
		writeError(w, http.StatusServiceUnavailable, err)
		return nil, false
	}
	if errors.Is(err, desk.ErrNotServed) {
		writeError(w, http.StatusForbidden, err)
		return nil, false
	}
	if err != nil {
		s.fail(w, err)
		return nil, false
	}
	return d, true
}

func (s *Server) deskTurn(w http.ResponseWriter, r *http.Request) {
	var req api.DeskTurn
	if !decode(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Text) == "" && len(req.Attachments) > 0 {
		req.Text = "See the attached file."
		if len(req.Attachments) > 1 {
			req.Text = "See the attached files."
		}
	}
	if strings.TrimSpace(req.Text) == "" {
		writeError(w, http.StatusBadRequest, errors.New("say something"))
		return
	}
	if req.About != nil {
		if err := req.About.Validate(); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
	}
	d, ok := s.deskFor(w, r, req.WorkspaceID)
	if !ok {
		return
	}
	// A reply to a desk question: check it before anything is sent, quote it so the desk
	// knows what is being answered, and close it once the turn is accepted. Any reply counts: the
	// person has engaged with the question, so it leaves Waiting on you whether or not the words
	// are a plain yes or no. The desk is told it was answered and asks again if it was not.
	text := req.Text
	var replyTo store.Question
	if req.ReplyTo != 0 {
		// The open check and the close are one step per question: two replies to one
		// question cannot both reach the desk, and a skip cannot slip between them.
		defer s.questionMu.lock(req.ReplyTo)()
		q, err := s.db(r.Context()).Question(r.Context(), req.ReplyTo)
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusNotFound, fmt.Errorf("no question %d", req.ReplyTo))
			return
		case err != nil:
			s.fail(w, err)
			return
		case q.State != store.QuestionOpen || q.WorkspaceID != d.Workspace().ID:
			writeError(w, http.StatusConflict, fmt.Errorf("%w: question %d is not open here", store.ErrConflict, q.ID))
			return
		}
		replyTo = q
		text = fmt.Sprintf("[Replying to your question %d: %s]\n\n%s", q.ID, oneLine(q.Text), req.Text)
	}
	if req.About != nil {
		text = req.About.Line() + "\n\n" + text
	}
	opts := desk.SendOpts{Topic: req.TopicID}
	if len(req.Attachments) > 0 {
		files, ferr := s.attachments()
		if ferr != nil {
			s.fail(w, ferr)
			return
		}
		// Check and take in one step, so two messages cannot both send one file.
		attachMu.Lock()
		defer attachMu.Unlock()
		if !s.checkTurnAttachments(w, r, d.Workspace().ID, req.Attachments) {
			return
		}
		opts.Attach = req.Attachments
		opts.Note = func(as []store.Attachment) string {
			fs := make([]attach.File, len(as))
			for i, a := range as {
				fs[i] = attach.File{Name: a.Name, Mime: a.Mime, Kind: a.Kind, Size: a.Size, SHA: a.SHA}
			}
			return files.Note(fs)
		}
	}
	opts.User = principalOf(r.Context()).actingUser()
	id, ahead, err := d.SendWith(r.Context(), text, opts)
	switch {
	case errors.Is(err, desk.ErrQueueFull):
		writeError(w, http.StatusTooManyRequests, err)
	case errors.Is(err, desk.ErrClosed):
		writeError(w, http.StatusServiceUnavailable, err)
	case err != nil:
		s.fail(w, err)
	default:
		// The person spoke: idle time counts from now.
		s.KeepGoing().Touch(r.Context(), d.Workspace().ID)
		if replyTo.ID != 0 {
			// The turn is already queued, so a failed close cannot fail the request: it is
			// retried once and then logged, and the question stays in Waiting on you until
			// the person replies again or skips it.
			var cerr error
			for try := 0; try < 2; try++ {
				var c store.Question
				c, cerr = s.db(r.Context()).CloseQuestion(context.WithoutCancel(r.Context()), replyTo.ID, store.QuestionAnswered, id, redact.String(req.Text))
				if cerr == nil {
					s.feedQuestion(r.Context(), store.FeedQuestionClosed, api.QuestionClosedLine(c), c.ID)
				}
				if cerr == nil || errors.Is(cerr, store.ErrConflict) {
					break
				}
			}
			if cerr != nil && !errors.Is(cerr, store.ErrConflict) {
				s.Log.Warn("close a replied question", "question", replyTo.ID, "err", cerr)
			}
		}
		writeJSON(w, http.StatusAccepted, api.DeskTurnAccepted{WorkspaceID: d.Workspace().ID, Turn: id, Ahead: ahead})
	}
}

func (s *Server) deskHistory(w http.ResponseWriter, r *http.Request) {
	d, ok := s.deskFor(w, r, 0)
	if !ok {
		return
	}
	q := r.URL.Query()
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	es, err := s.db(r.Context()).DeskHistory(r.Context(), d.Workspace().ID, before, limit+1)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := api.DeskHistory{Events: []store.DeskEvent{}}
	if len(es) > limit {
		out.More, es = true, es[1:]
	}
	if es != nil {
		out.Events = es
	}
	if q.Get("log") == "1" {
		// The desk log's per-turn rows (docs/desk-log.md), all of the workspace's.
		if out.TurnLog, err = s.db(r.Context()).DeskTurnLogs(r.Context(), d.Workspace().ID); err != nil {
			s.fail(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) deskStatus(w http.ResponseWriter, r *http.Request) {
	d, ok := s.deskFor(w, r, 0)
	if !ok {
		return
	}
	busy, queued := d.Busy()
	writeJSON(w, http.StatusOK, api.DeskStatus{
		WorkspaceID: d.Workspace().ID, Busy: busy, Queued: queued, Attached: d.Attached(),
		Session: d.Session(r.Context()), Model: s.deskModel(r.Context()), Wake: s.LiveConfig().Desk.WakeMode(),
	})
}

func (s *Server) deskInterrupt(w http.ResponseWriter, r *http.Request) {
	var req api.DeskWorkspace
	if !decodeOptional(w, r, &req) {
		return
	}
	d, ok := s.deskFor(w, r, req.WorkspaceID)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, api.DeskInterrupted{Interrupted: d.Interrupt()})
}

func (s *Server) deskNew(w http.ResponseWriter, r *http.Request) {
	var req api.DeskWorkspace
	if !decodeOptional(w, r, &req) {
		return
	}
	d, ok := s.deskFor(w, r, req.WorkspaceID)
	if !ok {
		return
	}
	if err := d.New(r.Context()); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, req)
}

// decodeOptional is decode for a body that may be empty.
func decodeOptional(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.ContentLength == 0 {
		return true
	}
	return decode(w, r, v)
}

// deskStream follows the desk's conversation as server-sent events (see api.PathDeskStream).
func (s *Server) deskStream(w http.ResponseWriter, r *http.Request) {
	d, ok := s.deskFor(w, r, 0)
	if !ok {
		return
	}
	if !s.deskStreams.take() {
		writeError(w, http.StatusServiceUnavailable, fmt.Errorf("%d clients already follow the desk", maxDeskStreams))
		return
	}
	defer s.deskStreams.give()
	ctx := r.Context()
	after, ok := streamStart(w, r)
	if !ok {
		return
	}
	if after < 0 {
		latest, err := s.db(ctx).DeskHistory(ctx, d.Workspace().ID, 0, 1)
		if err != nil {
			s.fail(w, err)
			return
		}
		after = 0
		if len(latest) > 0 {
			after = latest[0].Seq
		}
	}
	sub := d.Subscribe()
	defer d.Unsubscribe(sub)
	sse := newSSE(w)
	beat := time.NewTicker(heartbeat)
	defer beat.Stop()
	for {
		changed := d.Changed()
		es, err := s.db(ctx).DeskEvents(ctx, d.Workspace().ID, after, 200)
		if err != nil {
			s.Log.Error("desk stream", "err", err)
			return
		}
		for _, e := range es {
			if sse.event(e.Seq, e.Kind, e) != nil {
				return
			}
			after = e.Seq
		}
		if len(es) == 200 {
			continue
		}
		if sse.flush() != nil {
			return
		}
		select {
		case <-changed:
		case e := <-sub.Live:
			if sse.event(0, api.DeskPartial, e) != nil || sse.flush() != nil {
				return
			}
		case <-beat.C:
			if sse.ping() != nil {
				return
			}
		case <-ctx.Done():
			return
		case <-s.quit:
			return
		}
	}
}

// streamStart writes the stream's headers and says where to start: after the id in
// Last-Event-ID or ?after=, or -1 for after the newest.
func streamStart(w http.ResponseWriter, r *http.Request) (int64, bool) {
	from := r.Header.Get("Last-Event-ID")
	if from == "" {
		from = r.URL.Query().Get("after")
	}
	var after int64 = -1
	if from != "" && from != "latest" {
		n, err := strconv.ParseInt(from, 10, 64)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, fmt.Errorf("after %q: want an id, or latest", from))
			return 0, false
		}
		after = n
	}
	return after, true
}

// sse writes server-sent events. Nothing in it depends on the Host the client used, so
// it works the same through an SSH port forward to the loopback API.
type sse struct {
	w  http.ResponseWriter
	rc *http.ResponseController
}

func newSSE(w http.ResponseWriter) *sse {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	// A stream outlives the server's write timeout, if it has one.
	rc.SetWriteDeadline(time.Time{})
	return &sse{w: w, rc: rc}
}

// event writes one event; an id of 0 sends none, so a client's Last-Event-ID stays at
// the last stored event.
func (e *sse) event(id int64, kind string, data any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	var buf strings.Builder
	if id != 0 {
		fmt.Fprintf(&buf, "id: %d\n", id)
	}
	fmt.Fprintf(&buf, "event: %s\ndata: %s\n\n", kind, b)
	_, err = e.w.Write([]byte(buf.String()))
	return err
}

func (e *sse) ping() error {
	if _, err := e.w.Write([]byte(": ping\n\n")); err != nil {
		return err
	}
	return e.flush()
}

func (e *sse) flush() error { return e.rc.Flush() }

// streamSlots counts a kind of stream against its limit.
type streamSlots struct {
	n chan struct{}
}

func newSlots(max int) streamSlots { return streamSlots{n: make(chan struct{}, max)} }

func (c *streamSlots) take() bool {
	select {
	case c.n <- struct{}{}:
		return true
	default:
		return false
	}
}

func (c *streamSlots) give() { <-c.n }

// deskItems are the feed items the front desk may hear of: the desk is the default
// tenant's, and an item that wakes it names a run, a decision or a request by its ref.
// Background work writes its items through the unscoped store, so they sit in the default
// tenant's feed whatever row they are about; an item whose ref is not in the default
// tenant's view is left out, so the desk's summary never tells of another tenant's work.
func deskItems(st store.Store, items []store.FeedItem) []store.FeedItem {
	if st.Tenant() != 0 && st.Tenant() != store.DefaultTenantID {
		return nil
	}
	view, ctx := st, context.Background()
	if st.Tenant() == 0 {
		view = st.ForTenant(store.DefaultTenantID)
	}
	var out []store.FeedItem
	for _, it := range items {
		if deskRefOK(ctx, view, it) {
			out = append(out, it)
		}
	}
	return out
}

// deskRefOK says whether the row an item that wakes the desk names is in the view. An item
// of a kind that never wakes the desk is kept: the desk ignores it.
func deskRefOK(ctx context.Context, view store.Store, it store.FeedItem) bool {
	var err error
	switch api.EventKind(it.Kind) {
	case api.EventRunEnded, api.EventRunPassed, api.EventRunFailed, api.EventRunInterrupted, api.EventRunQuota:
		_, err = view.Run(ctx, it.Ref)
	case api.EventDecisionAsked:
		_, err = view.Decision(ctx, it.Ref)
	case api.EventRequestAttention:
		_, err = view.Request(ctx, it.Ref)
	}
	return err == nil
}
