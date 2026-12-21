package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/crook"
	"github.com/ubixsys/ubixshepherd/internal/scope"
	"github.com/ubixsys/ubixshepherd/internal/store"
	"github.com/ubixsys/ubixshepherd/internal/waiting"
)

// widenLane adds globs to an open lane's scope when the person approved them in a
// decision. It is the front desk's counterpart to `lane scope`: the person's own call,
// so the desk does it only in a turn they started and cites the answered decision, one
// raised by a run of this lane. The Fold judges the overlap with other open lanes.
func (s *Server) widenLane(w http.ResponseWriter, r *http.Request) {
	if !s.personsOnly(w, r, crook.ActionWidenScope) {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var req api.WidenLane
	if !decode(w, r, &req) {
		return
	}
	var add []string
	for _, g := range req.Add {
		if g = strings.TrimSpace(g); g != "" {
			add = append(add, g)
		}
	}
	if len(add) == 0 {
		writeError(w, http.StatusBadRequest, errors.New("add names no globs"))
		return
	}
	ctx := r.Context()
	lane, err := s.Store.Lane(ctx, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	if req.Decision <= 0 {
		writeError(w, http.StatusBadRequest, errors.New("decision is required: the answered decision in which the person approved these paths"))
		return
	}
	dec, err := s.Store.Decision(ctx, req.Decision)
	if err != nil {
		s.fail(w, err)
		return
	}
	if dec.State != store.DecisionAnswered {
		writeError(w, http.StatusConflict, fmt.Errorf("decision %d is %s: the person has not answered it", dec.ID, dec.State))
		return
	}
	run, err := s.Store.Run(ctx, dec.RunID)
	if err != nil {
		s.fail(w, err)
		return
	}
	if run.LaneID != lane.ID {
		writeError(w, http.StatusConflict, fmt.Errorf("decision %d was not raised in lane %s", dec.ID, lane.Name))
		return
	}
	by := "person"
	if principalOf(ctx).Role == RoleDesk {
		by = "desk"
	}
	lane, err = s.applyWiden(ctx, lane, add, dec.ID, by, clientName(r))
	if err != nil {
		s.foldError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, lane)
}

// applyWiden widens the lane through the Fold, which judges the overlap with other open
// lanes, and records the feed line that ties the change to the decision.
func (s *Server) applyWiden(ctx context.Context, lane store.Lane, add []string, decision int64, by, client string) (store.Lane, error) {
	lane, err := s.Fold.Rescope(ctx, lane.ID, add, nil)
	if err != nil {
		return lane, err
	}
	s.Log.Info("lane scope widened", "lane", lane.Name, "add", add, "decision", decision, "by", by, "client", client)
	s.Store.AddFeed(ctx, store.FeedLaneOpened, fmt.Sprintf("lane %s scope widened by %s: +%s (decision %d); scope is now %s",
		lane.Name, by, strings.Join(add, ", "), decision, strings.Join(lane.Scope, ", ")), lane.ID)
	s.refreshView(lane.RepoID)
	return lane, nil
}

// widenOnAnswer widens the asking lane by the paths the person just approved, as part of
// the answer. A refusal (another open lane holds an overlapping glob) leaves the answer
// recorded and says why in the feed. Only a person's answer reaches it: answerDecision
// sits behind personsAnswer.
func (s *Server) widenOnAnswer(r *http.Request, d store.Decision) {
	ctx := r.Context()
	skip := func(laneName string, laneID int64, add []string, why any) {
		s.Log.Warn("scope not widened on approval", "lane", laneName, "decision", d.ID, "err", why)
		s.Store.AddFeed(ctx, store.FeedLaneOpened, fmt.Sprintf("lane %s scope not widened by the answer to decision %d (+%s): %v; the answer stands",
			laneName, d.ID, strings.Join(add, ", "), why), laneID)
	}
	if !waiting.ApprovesWiden(d) {
		return
	}
	run, err := s.Store.Run(ctx, d.RunID)
	if err != nil {
		s.Log.Warn("scope not widened on approval: run lookup", "decision", d.ID, "err", err)
		return
	}
	lane, err := s.Store.Lane(ctx, run.LaneID)
	if err != nil {
		s.Log.Warn("scope not widened on approval: lane lookup", "decision", d.ID, "err", err)
		return
	}
	add, held := waiting.WidenPlan(lane, d)
	if len(held) > 0 {
		var parts []string
		for _, h := range held {
			parts = append(parts, h.Path+" ("+h.Reason+")")
		}
		s.Log.Warn("scope paths held back on approval", "lane", lane.Name, "decision", d.ID, "paths", parts)
		s.Store.AddFeed(ctx, store.FeedLaneOpened, fmt.Sprintf("lane %s scope not widened by the answer to decision %d for %s: widen those explicitly if you mean them",
			lane.Name, d.ID, strings.Join(parts, ", ")), lane.ID)
	}
	if len(add) == 0 {
		return
	}
	if lane.State != store.LaneOpen {
		skip(lane.Name, lane.ID, add, "the lane is not open")
		return
	}
	// Widening is its own Crook action, as for lane_widen: the verdict must allow both.
	if v := widenVerdict(ctx, crook.ActionWidenScope); !v.OK() {
		skip(lane.Name, lane.ID, add, v.Reason)
		return
	}
	if _, err := s.applyWiden(ctx, lane, add, d.ID, "person", clientName(r)); err != nil {
		skip(lane.Name, lane.ID, add, err)
	}
}

// widenVerdict is Crook's verdict on a widening; a variable so a test can refuse one.
var widenVerdict = personVerdict

// wireAutoWiden lets the Runner widen a lane's scope by rule through the Fold, which
// judges the overlap with other open lanes. It does so only when the config in force
// has a repo (or the defaults) set to `widen: auto`; otherwise the Runner is left as it
// was and no widening happens. The setting is read when the daemon starts.
func (s *Server) wireAutoWiden() {
	if s.Runner == nil || s.Fold == nil || s.Runner.Rescope != nil {
		return
	}
	cfg := s.LiveConfig()
	on := cfg.Defaults.Widen == config.WidenAuto
	for _, p := range cfg.Repos {
		on = on || p.Widen == config.WidenAuto
	}
	if on {
		s.Runner.Rescope = s.Fold.Rescope
	}
}

// narrowLane shrinks an open lane's own scope: drop globs it holds, and hold globs inside
// the scope as it was in their place (scope.Narrow). It never takes new ground, so it is
// the desk's to do in any turn, on this daemon or on a worker through its link; widening
// stays widenLane's, on the person's decision.
func (s *Server) narrowLane(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var req api.NarrowLane
	if !decode(w, r, &req) {
		return
	}
	if len(req.Drop) == 0 && len(req.To) == 0 {
		writeError(w, http.StatusBadRequest, errors.New("give drop, to, or both"))
		return
	}
	ctx := r.Context()
	lane, err := s.db(ctx).Lane(ctx, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	next, err := scope.Narrow(lane.Scope, req.Drop, req.To)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("lane %s: %w", lane.Name, err))
		return
	}
	add, remove := scopeDiff(lane.Scope, next)
	if len(add) == 0 && len(remove) == 0 {
		writeJSON(w, http.StatusOK, lane)
		return
	}
	if lane, err = s.Fold.Rescope(ctx, lane.ID, add, remove); err != nil {
		s.foldError(w, err)
		return
	}
	by := "person"
	if principalOf(ctx).actor() == crook.ActorDesk {
		by = "desk"
	}
	s.Log.Info("lane scope narrowed", "lane", lane.Name, "add", add, "remove", remove, "by", by, "client", clientName(r))
	s.db(ctx).AddFeed(ctx, store.FeedLaneOpened, fmt.Sprintf("lane %s scope narrowed by %s; scope is now %s", lane.Name, by, strings.Join(lane.Scope, ", ")), lane.ID)
	s.refreshView(lane.RepoID)
	writeJSON(w, http.StatusOK, lane)
}

// scopeDiff is what turns scope from into scope to: the globs to add, then remove.
func scopeDiff(from, to []string) (add, remove []string) {
	for _, g := range to {
		if !slices.Contains(from, g) {
			add = append(add, g)
		}
	}
	for _, g := range from {
		if !slices.Contains(to, g) {
			remove = append(remove, g)
		}
	}
	return add, remove
}
