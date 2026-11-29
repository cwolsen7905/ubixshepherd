package daemon

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/auth"
	"github.com/ubixsys/ubixshepherd/internal/crook"
	"github.com/ubixsys/ubixshepherd/internal/desk"
	"github.com/ubixsys/ubixshepherd/internal/dispatch"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// Roles a token can have. The operator token is the one in daemon.json, for the person
// and their own tools; worker and desk tokens are minted by the daemon and live only in
// its memory, so a restart revokes them all.
//
// Scoped tokens stop accidents and tool misuse: an agent's tools cannot answer its own
// decision or start another agent. They are not isolation: an agent running as the
// same OS user can read daemon.json and use the operator token.
const (
	RoleOperator = "operator"
	// RoleWorker is an agent Shepherd started: one run, and only what the worker tools
	// need.
	RoleWorker = "worker"
	// RoleDesk is the front desk the daemon runs: the operator tools, but answering a
	// decision only in a turn the person started.
	RoleDesk = "desk"
)

// principal is who a request comes from.
type principal struct {
	Role string
	// Run is the run a worker token belongs to.
	Run int64
	// Human says a desk token is for a turn the person started; Session is the desk's
	// agent session, for the origin of what it opens.
	Human   bool
	Session string
	// Turn is the desk turn a desk token was minted for: the turn the desk's topic
	// tools file when they name a topic. 0 for a token with no turn.
	Turn int64
	// web is a browser's session (RoleWeb).
	web *webSession
	// device is the id of the device token a RoleWeb request came with (hosted mode).
	device string
	// user is whose device token it is (hosted mode); a session names its own.
	user int64
	// member is the cluster member a RoleLink credential belongs to.
	member string
	// linkUser and linkRole are, for a RoleLinkAct principal, the person at the
	// controller who asked and the role the action is taken with here (clusteract.go).
	linkUser string
	linkRole auth.Role
	// tenant is the tenant the request acts in, and tenantSlug its slug (tenant.go);
	// 0 before auth resolves it. role is a user's role there; "" is the system
	// principal (the operator, a desk or a worker), which no role rule holds.
	tenant     int64
	tenantSlug string
	role       auth.Role
	// home is the tenant a worker or desk token acts in, fixed when it is minted: the
	// run's lane's, or the desk's workspace's. 0 is the default tenant.
	home int64
	// actsFor is the user a worker or desk token acts for: the user who started the run,
	// or who sent the desk's turn. 0 is Shepherd itself.
	actsFor int64
}

// actor is who Crook sees acting for the principal: the front desk is the person's only
// in a turn they started.
func (p principal) actor() crook.Actor {
	switch p.Role {
	case RoleWorker:
		return crook.ActorWorker
	case RoleLinkCall:
		return crook.ActorDaemon
	case RoleLinkAct:
		// The controller says whether a person asked: it is the person's login.
		if !p.Human {
			return crook.ActorDesk
		}
	case RoleDesk:
		if !p.Human {
			return crook.ActorDesk
		}
	}
	return crook.ActorPerson
}

type principalKey struct{}

// actingUser is the user the principal acts for, by id: a browser session's or device
// token's user, the user a worker or desk token acts for, and 0 (Shepherd itself) for the
// operator token and a token that acts for nobody.
func (p principal) actingUser() int64 {
	switch p.Role {
	case RoleWeb:
		return p.userID()
	case RoleWorker, RoleDesk:
		return p.actsFor
	}
	return 0
}

// userID is the user a browser session or device token belongs to: the owner for
// anything else, as before there were users.
func (p principal) userID() int64 {
	switch {
	case p.web != nil && p.web.user != 0:
		return p.web.user
	case p.user != 0:
		return p.user
	}
	return auth.OwnerID
}

func principalOf(ctx context.Context) principal {
	p, _ := ctx.Value(principalKey{}).(principal)
	return p
}

// tokens are the scoped tokens minted since the daemon started, by the SHA-256 of the
// token: the raw value is handed out once and never kept.
type tokens struct {
	mu sync.Mutex
	by map[[32]byte]principal
}

func (t *tokens) mint(p principal) (string, error) {
	tok, err := newToken()
	if err != nil {
		return "", err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.by == nil {
		t.by = map[[32]byte]principal{}
	}
	t.by[sha256.Sum256([]byte(tok))] = p
	return tok, nil
}

func (t *tokens) lookup(tok string) (principal, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	p, ok := t.by[sha256.Sum256([]byte(tok))]
	return p, ok
}

// revoke ends every token whose principal match says so.
func (t *tokens) revoke(match func(principal) bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for k, p := range t.by {
		if match(p) {
			delete(t.by, k)
		}
	}
}

// MintWorker returns a token for one run's worker tools (dispatch.Credentials). It acts
// in the tenant of the run's lane, for the user who started the run.
func (s *Server) MintWorker(runID int64) (string, error) {
	if runID == 0 {
		return "", errors.New("a worker token needs a run")
	}
	ctx := context.Background()
	run, err := s.Store.Run(ctx, runID)
	if err != nil {
		return "", fmt.Errorf("a worker token for run %d: %w", runID, err)
	}
	home, err := s.Store.TenantOf(ctx, "runs", runID)
	if err != nil {
		return "", fmt.Errorf("a worker token for run %d: %w", runID, err)
	}
	return s.tokens.mint(principal{Role: RoleWorker, Run: runID, home: home, actsFor: run.StartedBy})
}

// Revoke ends the run's worker tokens (dispatch.Credentials).
func (s *Server) Revoke(runID int64) {
	s.tokens.revoke(func(p principal) bool { return p.Role == RoleWorker && p.Run == runID })
}

// MintDesk returns a desk token with no turn, workspace or user: it acts in the default
// tenant for Shepherd itself. Only a token for a turn the person started may answer a
// decision.
func (s *Server) MintDesk(human bool, session string) (string, error) {
	return s.MintDeskTurn(desk.TokenFor{Human: human, Session: session})
}

// MintDeskTurn returns a token for one turn of the front desk's operator tools
// (desk.Tokens): its topic tools file that turn, and it acts in the tenant of the desk's
// workspace for the user who sent the turn.
func (s *Server) MintDeskTurn(t desk.TokenFor) (string, error) {
	var home int64
	if t.Workspace != 0 {
		var err error
		if home, err = s.Store.TenantOf(context.Background(), "workspaces", t.Workspace); err != nil {
			return "", fmt.Errorf("a desk token for workspace %d: %w", t.Workspace, err)
		}
	}
	return s.tokens.mint(principal{Role: RoleDesk, Human: t.Human, Session: t.Session, Turn: t.Turn, home: home, actsFor: t.User})
}

// RevokeToken ends one scoped token (desk.Tokens).
func (s *Server) RevokeToken(tok string) {
	t := &s.tokens
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.by, sha256.Sum256([]byte(tok)))
}

// URL is the daemon's API base, once it listens (dispatch.Credentials).
func (s *Server) URL() string {
	if a := s.addr.Load(); a != nil {
		return "http://" + *a
	}
	return ""
}

// auth finds who a request is from: the operator token, a scoped token minted since the
// daemon started, or, with no token, a browser's session cookie (web.go). A request with
// a token never counts its cookie, and is refused when a browser sent it from another
// origin.
func (s *Server) auth(next http.Handler) http.Handler {
	want := []byte("Bearer " + s.Token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == api.PathClusterEnrol {
			// An enrolment has no token yet: the code in its body is the proof.
			next.ServeHTTP(w, r)
			return
		}
		got := r.Header.Get("Authorization")
		var p principal
		if tok, ok := strings.CutPrefix(got, "Bearer "); ok && strings.HasPrefix(tok, linkTokenPrefix) {
			// A link credential is its own kind: it is never a device token, and it opens
			// the link and nothing else.
			var ok bool
			if p, ok = s.linkPrincipal(r, tok); !ok {
				writeError(w, http.StatusUnauthorized, errors.New("missing, wrong or revoked link credential"))
				return
			}
			if r.URL.Path != api.PathClusterLink {
				writeError(w, http.StatusForbidden, errors.New("a link credential opens the link and nothing else"))
				return
			}
		} else if got == "" {
			var err error
			if p, err = s.webPrincipal(r); err != nil {
				writeError(w, http.StatusForbidden, err)
				return
			}
		} else if o := r.Header.Get("Origin"); o != "" && !sameOrigin(r) {
			writeError(w, http.StatusForbidden, fmt.Errorf("a request from %s cannot use a token here", o))
			return
		} else if isPublic(r) {
			// The public listener takes device tokens only: the operator token is
			// answered 404 before it gets here, and worker and desk tokens never leave
			// the machine.
			var ok bool
			if p, ok = s.deviceAuth(w, r, got); !ok {
				return
			}
		} else if subtle.ConstantTimeCompare([]byte(got), want) == 1 {
			p = principal{Role: RoleOperator}
		} else if tok, ok := strings.CutPrefix(got, "Bearer "); ok && tok != "" {
			if p, ok = s.tokens.lookup(tok); !ok {
				p = principal{}
			}
		}
		if p.Role == "" && got == "" {
			if isPublic(r) {
				writeError(w, http.StatusUnauthorized, errors.New("not signed in: log in at "+hostedOf(r).pub.URL))
				return
			}
			writeError(w, http.StatusUnauthorized, errors.New("not signed in: run shepherd web for a sign-in link"))
			return
		}
		if p.Role == "" {
			writeError(w, http.StatusUnauthorized, errors.New("missing, wrong or revoked token"))
			return
		}
		if p.Role != RoleLink {
			var code int
			var err error
			if p, code, err = s.resolveTenant(r, p); err != nil {
				writeError(w, code, err)
				return
			}
		}
		if sw, ok := w.(*statusWriter); ok {
			sw.role = p.Role
		}
		ctx := context.WithValue(r.Context(), principalKey{}, p)
		// The Runner keeps the unscoped store: this tells it the tenant and user of what
		// it does for the request (the spend it records, who a run is started by).
		ctx = dispatch.WithActing(ctx, dispatch.Acting{Tenant: p.tenant, User: p.actingUser()})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// access is which scoped roles may call a route; the operator may call every one.
type access uint8

const (
	operatorOnly access = 0
	// forDesk: the front desk may call it.
	forDesk access = 1 << iota
	// forWorker: a worker may call it; the handler, or ownRun, keeps it to its own run.
	forWorker
	// ownRun: a worker only for the run named by the path's {id}.
	ownRun
	// forWeb: a browser session may call it, as it may every forDesk route.
	forWeb
)

// guard refuses a request from a role the route is not for, before its handler runs.
// Crook makes the call; the route's pattern names the action. A user is also held to the
// route's rule in routeRules (tenant_roles.go): their least role in the tenant, and
// whether the route is the deployment's. A pattern with no rule panics here, so every
// route is classified.
func guard(pattern string, a access, h http.HandlerFunc) http.HandlerFunc {
	rule := ruleFor(pattern)
	return func(w http.ResponseWriter, r *http.Request) {
		v, known := routeVerdict(pattern, a, r)
		switch {
		case !known:
			writeError(w, http.StatusUnauthorized, errors.New("missing, wrong or revoked token"))
		case !v.OK():
			writeError(w, http.StatusForbidden, errors.New(v.Reason))
		case roleVerdict(principalOf(r.Context()), rule) != "":
			writeError(w, http.StatusForbidden, errors.New(roleVerdict(principalOf(r.Context()), rule)))
		default:
			h(w, r)
		}
	}
}

// routeVerdict is Crook's answer to whether the caller's role may call the route; known
// is false for a request with no role Shepherd knows.
func routeVerdict(pattern string, a access, r *http.Request) (crook.Verdict, bool) {
	p := principalOf(r.Context())
	rf := crook.RouteFacts{}
	switch p.Role {
	case RoleOperator:
	case RoleDesk, RoleLinkCall, RoleLinkAct:
		// A call from the controller may ask only what the worker's API offers its desk
		// (and, before that, only what its allow list holds: clustercall.go).
		if a&forDesk == 0 {
			rf.Denied = crook.DeniedDesk
		}
	case RoleWeb:
		if a&(forDesk|forWeb) == 0 {
			rf.Denied = crook.DeniedWeb
		}
	case RoleWorker:
		if a&(forWorker|ownRun) == 0 {
			rf.Denied = crook.DeniedWorker
		} else if a&ownRun != 0 {
			if id, err := strconv.ParseInt(r.PathValue("id"), 10, 64); err != nil || id != p.Run {
				rf.Denied, rf.Run = crook.DeniedOtherRun, p.Run
			}
		}
	default:
		return crook.Verdict{}, false
	}
	return crook.Check(r.Context(), crook.Request{Action: crook.RouteAction(pattern), Actor: p.actor(), Facts: crook.Facts{Route: &rf}}), true
}

// workerLane is the lane of the run a worker's token is for, or nil when the request is
// not from a worker.
func (s *Server) workerLane(r *http.Request) (*store.Lane, error) {
	p := principalOf(r.Context())
	if p.Role != RoleWorker {
		return nil, nil
	}
	run, err := s.db(r.Context()).Run(r.Context(), p.Run)
	if err != nil {
		return nil, err
	}
	l, err := s.db(r.Context()).Lane(r.Context(), run.LaneID)
	if err != nil {
		return nil, err
	}
	return &l, nil
}

// clientName is what the request's log line names the caller: its role, and the name it
// gave itself.
func clientName(r *http.Request) string {
	c := r.Header.Get(api.ClientHeader)
	if c == "" {
		c = "unknown"
	}
	return c
}

// personsAnswer guards answering a decision. An answer is the person's: the front desk
// records one only in a turn they started, never in one Shepherd started to tell it
// about the swarm.
func (s *Server) personsAnswer(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.personsOnly(w, r, crook.ActionDecisionAnswer) {
			return
		}
		h(w, r)
	}
}

// personsOnly asks Crook whether the caller may take an action that is the person's. When
// it may not, the request is answered with a 403 and the reason.
func (s *Server) personsOnly(w http.ResponseWriter, r *http.Request, a crook.Action) bool {
	v := personVerdict(r.Context(), a)
	if v.OK() {
		return true
	}
	writeError(w, http.StatusForbidden, errors.New(v.Reason))
	return false
}

// personVerdict is Crook's answer to whether the caller in ctx may take a person-only
// action.
func personVerdict(ctx context.Context, a crook.Action) crook.Verdict {
	return crook.Check(ctx, crook.Request{Action: a, Actor: principalOf(ctx).actor()})
}
