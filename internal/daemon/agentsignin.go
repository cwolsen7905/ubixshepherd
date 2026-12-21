package daemon

// Agent sign-ins (docs/agent-signin.md): a key or token a person pastes so that the agent
// CLIs in the daemon's machine are signed in without anyone logging in there. The values
// are kept by agentauth in the Shepherd home, never in the store; these handlers answer
// only their kind and when they were set.

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/agentauth"
	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/auth"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// SignInDir is the directory of the Shepherd home that keeps the agent sign-ins.
const SignInDir = "agent-signins"

// signIns is the keeper of the agent sign-ins, in the Shepherd home; nil before the home
// is known.
func (s *Server) signIns() *agentauth.Keeper {
	s.signInMu.Lock()
	defer s.signInMu.Unlock()
	if s.Home == "" {
		return nil
	}
	if dir := filepath.Join(s.Home, SignInDir); s.signInKeeper == nil || s.signInKeeper.Dir != dir {
		s.signInKeeper = &agentauth.Keeper{Dir: dir}
	}
	return s.signInKeeper
}

// AgentEnv is what an agent's process gets for its sign-in on work of the tenant for user
// (0 for Shepherd's own): the runner's and the desk's SignIn.
func (s *Server) AgentEnv(_ context.Context, agent string, tenant, user int64) (set, unset []string, err error) {
	return s.signIns().Env(agent, tenant, user)
}

// deskSignIn is the desk's SignIn: the sign-in for a turn in the workspace, in the
// workspace's tenant.
func (s *Server) deskSignIn(ctx context.Context, workspace, user int64) (set, unset []string, err error) {
	tenant, err := s.Store.TenantOf(ctx, "workspaces", workspace)
	if err != nil {
		return nil, nil, err
	}
	return s.AgentEnv(ctx, "claude", tenant, user)
}

// signInCaller is who a sign-in request is for: its tenant, its user (0 for none), and
// whether it may set or remove the tenant's.
func signInCaller(ctx context.Context) (tenant, user int64, canTenant bool) {
	p := principalOf(ctx)
	tenant = p.tenant
	if tenant <= 0 {
		tenant = store.DefaultTenantID
	}
	if p.Role == RoleWeb {
		user = p.actingUser()
	}
	return tenant, user, p.role == "" || atLeast(p.role, auth.RoleAdmin)
}

// signInView is the agent's sign-in as the caller in ctx sees it.
func (s *Server) signInView(ctx context.Context, a agentauth.Agent) (api.AgentSignIn, error) {
	tenant, user, canTenant := signInCaller(ctx)
	// Whose work the caller speaks for: a browser's user, and also the person a desk turn
	// or a device token acts for. The desk reads both scopes so it never says there is no
	// sign-in while the person's own is the one its turns use. Keeping one stays the
	// browser's (signInScope).
	if u := principalOf(ctx).actingUser(); user == 0 && u > 0 {
		user = u
	}
	v := api.AgentSignIn{Agent: a.Name, Label: a.Label, Kinds: a.KindText, ForUser: user > 0, CanTenant: canTenant, Machine: agentauth.Machine()}
	k := s.signIns()
	if k == nil {
		return v, errors.New("this daemon has no home to keep sign-ins in")
	}
	state := func(i *agentauth.Info) *api.SignInState {
		if i == nil {
			return nil
		}
		return &api.SignInState{Kind: i.Kind, Set: i.Set}
	}
	if user > 0 {
		i, err := k.Info(a.Name, tenant, user)
		if err != nil {
			return v, err
		}
		v.User = state(i)
	}
	i, err := k.Info(a.Name, tenant, 0)
	if err != nil {
		return v, err
	}
	v.Tenant = state(i)
	return v, nil
}

// agentSignIns answers GET api.PathAgentSignIns.
func (s *Server) agentSignIns(w http.ResponseWriter, r *http.Request) {
	out := api.AgentSignIns{Agents: []api.AgentSignIn{}}
	for _, name := range agentauth.Names() {
		a, _ := agentauth.For(name)
		v, err := s.signInView(r.Context(), a)
		if err != nil {
			s.fail(w, err)
			return
		}
		out.Agents = append(out.Agents, v)
	}
	writeJSON(w, http.StatusOK, out)
}

// signInScope is the user a set or remove acts on (0 for the tenant's), or the reason it
// may not.
func signInScope(ctx context.Context, scope string) (tenant, user int64, code int, err error) {
	tenant, user, canTenant := signInCaller(ctx)
	switch scope {
	case "":
	case agentauth.ScopeUser:
		if user == 0 {
			return 0, 0, http.StatusBadRequest, errors.New("this caller is no user: a sign-in it sets is the tenant's (scope tenant)")
		}
	case agentauth.ScopeTenant:
		user = 0
	default:
		return 0, 0, http.StatusBadRequest, errors.New("scope is user or tenant")
	}
	if user == 0 && !canTenant {
		return 0, 0, http.StatusForbidden, errors.New("the tenant's sign-in is an admin's to set or remove; set your own (scope user)")
	}
	return tenant, user, 0, nil
}

// agentSignIn answers POST api.PathAgentSignIn: keep the value for the caller or the
// tenant. The value is never logged or answered.
func (s *Server) agentSignIn(w http.ResponseWriter, r *http.Request) {
	a, ok := agentauth.For(r.PathValue("agent"))
	if !ok {
		writeError(w, http.StatusNotFound, agentauth.Unknown(r.PathValue("agent")))
		return
	}
	var req api.SetAgentSignIn
	if !decode(w, r, &req) {
		return
	}
	tenant, user, code, err := signInScope(r.Context(), req.Scope)
	if err != nil {
		writeError(w, code, err)
		return
	}
	k := s.signIns()
	if k == nil {
		s.fail(w, errors.New("this daemon has no home to keep sign-ins in"))
		return
	}
	if _, _, err := a.Value(req.Value); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	info, err := k.Put(a.Name, req.Value, tenant, user, time.Now())
	if err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("agent signed in", "agent", a.Name, "tenant", tenant, "user", user, "kind", info.Kind)
	s.answerSignIn(w, r, a)
}

// agentSignOut answers POST api.PathAgentSignOut: forget the caller's or the tenant's.
func (s *Server) agentSignOut(w http.ResponseWriter, r *http.Request) {
	a, ok := agentauth.For(r.PathValue("agent"))
	if !ok {
		writeError(w, http.StatusNotFound, agentauth.Unknown(r.PathValue("agent")))
		return
	}
	var req api.RemoveAgentSignIn
	if !decodeOptional(w, r, &req) {
		return
	}
	tenant, user, code, err := signInScope(r.Context(), req.Scope)
	if err != nil {
		writeError(w, code, err)
		return
	}
	k := s.signIns()
	if k == nil {
		s.fail(w, errors.New("this daemon has no home to keep sign-ins in"))
		return
	}
	had, err := k.Remove(a.Name, tenant, user)
	if err != nil {
		s.fail(w, err)
		return
	}
	if had {
		s.Log.Info("agent signed out", "agent", a.Name, "tenant", tenant, "user", user)
	}
	s.answerSignIn(w, r, a)
}

func (s *Server) answerSignIn(w http.ResponseWriter, r *http.Request, a agentauth.Agent) {
	v, err := s.signInView(r.Context(), a)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}
