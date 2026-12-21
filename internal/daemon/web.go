package daemon

// The browser's way in: the web UI, sign-in links, session cookies, and the checks every
// browser request passes (see api/web.go for the routes).
//
// Threat model. The daemon listens on loopback only; remote use is an SSH tunnel to that
// port. What it defends against:
//
//   - A web page in the person's browser (any site, or another server on loopback at a
//     different port, which a browser counts as the same site) making the browser call
//     the API. Cookies do not isolate ports and SameSite treats every loopback port as one
//     site, so SameSite=Strict alone is not enough: a cookie request must also carry
//     the daemon's own Origin (or same-origin Sec-Fetch-Site), and a write must carry the
//     session's CSRF token in a header, which a cross-origin page can neither read nor
//     set without CORS, which the daemon never grants.
//   - DNS rebinding: a name the attacker controls, re-pointed at 127.0.0.1, makes the
//     page same-origin with the daemon in the browser's eyes. Every request must name a
//     loopback host in its Host header, so a rebound name is refused before auth.
//   - The operator token leaking through the browser. The browser never sees it: the CLI
//     trades it for a one-time sign-in code (random, a minute long, single use, compared
//     in constant time), and the code for a session cookie (random, HttpOnly,
//     SameSite=Strict, Path=/v1, 12 hours, kept in the store only as a hash, revocable).
//     The code is in the link's query, which the request log never records (it logs the
//     path), and the exchange redirects at once with no-referrer.
//   - Clickjacking an answer: pages refuse framing (CSP frame-ancestors and
//     X-Frame-Options).
//   - A stolen cookie's reach: a browser session has the web role, the front desk's
//     powers plus the conversation and the person's answers, not the operator's setup
//     routes or sign-in minting, so it cannot make itself a fresh link.
//
// What it does not: a process running as the same OS user can read daemon.json and use
// the operator token; with the operator token, a sign-in link is one
// call away. Another local user can see the link in the browser opener's arguments for
// the moment it runs, and could race the browser to spend it; `shepherd web --print` on a
// shared machine avoids that. Plain HTTP on loopback has no Secure cookies; TLS for direct
// remote access is later work and off by default.

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/auth"
	"github.com/ubixsys/ubixshepherd/internal/login"
	"github.com/ubixsys/ubixshepherd/internal/store"
	"github.com/ubixsys/ubixshepherd/internal/webui"
)

// RoleWeb is a browser session: the front desk's routes, the front desk conversation, and
// the person's answers; not the daemon's setup.
const RoleWeb = "web"

const (
	// signinTTL is how long a sign-in link works; it works once.
	signinTTL = time.Minute
	// webSessionTTL is how long a browser session lasts; signing in again starts a new
	// one.
	webSessionTTL = 12 * time.Hour
	// webSessionMaxAge caps a session from its creation, however active it is.
	webSessionMaxAge = 7 * 24 * time.Hour
	// At most this many links wait to be used, and this many sessions are live; past
	// that the oldest goes.
	maxSigninCodes = 16
	maxWebSessions = 32
	// webSeenEvery is the least time between writes of a session's last-seen time, so
	// page loads do not each write to the store.
	webSeenEvery = time.Minute
	// webStoreTimeout bounds a write of a session's expiry, made under the session lock.
	webStoreTimeout = 3 * time.Second
)

// webAuth holds the sign-in codes and browser sessions, by the SHA-256 of their values:
// the raw values are handed out once and never kept. Sessions are kept in the store too,
// so they survive a restart; sign-in codes are memory only, a minute long.
type webAuth struct {
	mu    sync.Mutex
	codes []signinCode
	// st keeps the sessions; nil keeps them in memory only. They are loaded on first use.
	st       store.Store
	loaded   bool
	sessions map[[32]byte]*webSession
	// warn reports a store failure; memory stays authoritative.
	warn func(msg string, err error)
	// now is the clock, for tests.
	now func() time.Time
	// hosted is hosted mode's state (account.go); empty without daemon.public.
	hosted hostedState
}

type signinCode struct {
	hash    [32]byte
	expires time.Time
	// allowSettings: the session this code starts may save config changes.
	allowSettings bool
}

type webSession struct {
	hash     [32]byte
	csrf     string
	port     string
	created  time.Time
	lastSeen time.Time
	// saved is when lastSeen was last written to the store.
	saved time.Time
	// slid is when expires was last pushed forward by activity or an extend.
	slid    time.Time
	expires time.Time
	// allowSettings says this session may save config changes. It is memory only: a
	// session loaded from the store after a restart reads settings but cannot write.
	allowSettings bool
	// user is whose session it is: the owner for one the sign-in link started.
	user int64
}

func (ws *webSession) key() string { return hex.EncodeToString(ws.hash[:]) }

func (a *webAuth) warnf(msg string, err error) {
	if a.warn != nil {
		a.warn(msg, err)
	}
}

// load reads the live sessions from the store, once; a failure is tried again on the next
// call. The caller holds mu.
func (a *webAuth) load() {
	if a.loaded || a.st == nil {
		return
	}
	if a.sessions == nil {
		a.sessions = map[[32]byte]*webSession{}
	}
	rows, err := a.st.LiveWebSessions(context.Background(), a.clock())
	if err != nil {
		a.warnf("web sessions not loaded", err)
		return
	}
	a.loaded = true
	for _, r := range rows {
		raw, err := hex.DecodeString(r.Hash)
		if err != nil || len(raw) != 32 {
			continue
		}
		ws := &webSession{csrf: r.CSRF, port: r.Port, created: r.Created, lastSeen: r.LastSeen, saved: r.LastSeen, slid: r.LastSeen, expires: r.Expires, user: r.UserID}
		if ws.user == 0 {
			ws.user = auth.OwnerID
		}
		copy(ws.hash[:], raw)
		a.sessions[ws.hash] = ws
	}
}

// lastPort is the listen port of the newest live session, "" if none: the port the
// daemon tries first, so that session's cookie still names it.
func (a *webAuth) lastPort() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.load()
	var newest *webSession
	now := a.clock()
	for _, s := range a.sessions {
		if s.port != publicPort && now.Before(s.expires) && (newest == nil || s.created.After(newest.created)) {
			newest = s
		}
	}
	if newest == nil {
		return ""
	}
	return newest.port
}

// forget drops a session from the store, best effort. The caller holds mu.
func (a *webAuth) forget(ws *webSession) {
	if a.st == nil {
		return
	}
	if err := a.st.DeleteWebSession(context.Background(), ws.key()); err != nil {
		a.warnf("web session not removed from the store", err)
	}
}

func (a *webAuth) clock() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

// mintCode returns a new sign-in code and when it stops working.
func (a *webAuth) mintCode(allowSettings bool) (string, time.Time, error) {
	code, err := newToken()
	if err != nil {
		return "", time.Time{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.clock()
	a.codes = slices.DeleteFunc(a.codes, func(c signinCode) bool { return !now.Before(c.expires) })
	if len(a.codes) >= maxSigninCodes {
		a.codes = a.codes[1:]
	}
	exp := now.Add(signinTTL)
	a.codes = append(a.codes, signinCode{hash: sha256.Sum256([]byte(code)), expires: exp, allowSettings: allowSettings})
	return code, exp, nil
}

// spend uses up a sign-in code: ok if it was live, and allowSettings if it was minted
// for a session that may save settings. Every waiting code is compared, in constant
// time, so how long it takes says nothing about the code.
func (a *webAuth) spend(code string) (allowSettings, ok bool) {
	if code == "" {
		return false, false
	}
	h := sha256.Sum256([]byte(code))
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.clock()
	found := -1
	for i, c := range a.codes {
		if subtle.ConstantTimeCompare(h[:], c.hash[:]) == 1 && now.Before(c.expires) {
			found = i
		}
	}
	if found < 0 {
		return false, false
	}
	allowSettings = a.codes[found].allowSettings
	a.codes = slices.Delete(a.codes, found, found+1)
	return allowSettings, true
}

// start begins a browser session for the owner: its cookie value, and the session.
func (a *webAuth) start(port string, allowSettings bool) (string, *webSession, error) {
	return a.startFor(port, allowSettings, auth.OwnerID)
}

// startFor begins a browser session for a user. The cap on live sessions is per user, so
// one person signing in again and again ends only their own oldest session.
func (a *webAuth) startFor(port string, allowSettings bool, user int64) (string, *webSession, error) {
	val, err := newToken()
	if err != nil {
		return "", nil, err
	}
	csrf, err := newToken()
	if err != nil {
		return "", nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.load()
	if a.sessions == nil {
		a.sessions = map[[32]byte]*webSession{}
	}
	now := a.clock()
	var oldest *webSession
	mine := 0
	for k, s := range a.sessions {
		if !now.Before(s.expires) {
			delete(a.sessions, k)
			a.forget(s)
		} else if s.user == user {
			mine++
			if oldest == nil || s.expires.Before(oldest.expires) {
				oldest = s
			}
		}
	}
	if mine >= maxWebSessions && oldest != nil {
		delete(a.sessions, oldest.hash)
		a.forget(oldest)
	}
	ws := &webSession{hash: sha256.Sum256([]byte(val)), csrf: csrf, port: port,
		created: now, lastSeen: now, saved: now, slid: now, expires: now.Add(webSessionTTL), allowSettings: allowSettings, user: user}
	if a.st != nil {
		// Bounded: the lock is held, and a stalled store must not stall every request.
		ctx, cancel := context.WithTimeout(context.Background(), webStoreTimeout)
		defer cancel()
		err := a.st.SaveWebSession(ctx, store.WebSession{
			Hash: ws.key(), CSRF: csrf, Port: port, Created: now, LastSeen: now, Expires: ws.expires, UserID: user})
		if err != nil {
			return "", nil, fmt.Errorf("keep the session: %w", err)
		}
	}
	a.sessions[ws.hash] = ws
	return val, ws, nil
}

// session finds the live session a cookie value names.
func (a *webAuth) session(val string) (*webSession, bool) {
	if val == "" {
		return nil, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.load()
	h := sha256.Sum256([]byte(val))
	ws, ok := a.sessions[h]
	if !ok {
		return nil, false
	}
	now := a.clock()
	if !now.Before(ws.expires) {
		delete(a.sessions, h)
		a.forget(ws)
		return nil, false
	}
	ws.lastSeen = now
	if a.st != nil && now.Sub(ws.saved) >= webSeenEvery {
		if err := a.st.TouchWebSession(context.Background(), ws.key(), now); err != nil {
			a.warnf("web session's last-seen time not saved", err)
		} else {
			ws.saved = now
		}
	}
	return ws, true
}

// push moves a live session's expiry to now+webSessionTTL, never past its absolute cap,
// and persists it. It says whether expires moved; when the store refuses the write the
// expiry stays as it was, so the cookie never claims more than a restart would keep. The
// caller holds a.mu.
func (a *webAuth) push(ws *webSession, now time.Time) (bool, error) {
	next := now.Add(webSessionTTL)
	if limit := ws.created.Add(webSessionMaxAge); next.After(limit) {
		next = limit
	}
	if !next.After(ws.expires) {
		return false, nil
	}
	if a.st != nil {
		// Bounded: the lock is held, and a stalled store must not stall every request.
		ctx, cancel := context.WithTimeout(context.Background(), webStoreTimeout)
		defer cancel()
		// The whole row is written again: it keeps whose session it is, or a restart would
		// read it back as the owner's.
		err := a.st.SaveWebSession(ctx, store.WebSession{
			Hash: ws.key(), CSRF: ws.csrf, Port: ws.port, Created: ws.created, LastSeen: now, Expires: next, UserID: ws.user})
		if err != nil {
			a.warnf("web session's expiry not saved", err)
			return false, err
		}
		ws.saved = now
	}
	ws.expires, ws.slid, ws.lastSeen = next, now, now
	return true, nil
}

// slide pushes a session's expiry forward for person activity, at most once per
// webSeenEvery. It never revives an expired session.
func (a *webAuth) slide(ws *webSession) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.clock()
	if !now.Before(ws.expires) || now.Sub(ws.slid) < webSeenEvery {
		return false
	}
	moved, _ := a.push(ws, now)
	return moved
}

// extend is the person asking for more time: like slide, without the throttle. It
// refuses an expired session, and says whether the expiry moved (false at the cap). A
// store that refuses the write is an error: the person must know it did not extend.
func (a *webAuth) extend(ws *webSession) (live, moved bool, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.clock()
	if !now.Before(ws.expires) {
		return false, false, nil
	}
	moved, err = a.push(ws, now)
	return true, moved, err
}

// endUser ends every session of one user, in memory and in the store, and says how many.
func (a *webAuth) endUser(user int64) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.load()
	n := 0
	for k, s := range a.sessions {
		if s.user == user {
			delete(a.sessions, k)
			a.forget(s)
			n++
		}
	}
	return n
}

// end ends one session, or every one when ws is nil, and says how many ended.
func (a *webAuth) end(ws *webSession) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.load()
	if ws == nil {
		n := len(a.sessions)
		clear(a.sessions)
		if a.st != nil {
			stored, err := a.st.DeleteWebSessions(context.Background())
			if err != nil {
				a.warnf("web sessions not removed from the store", err)
			}
			n = max(n, stored)
		}
		return n
	}
	if _, ok := a.sessions[ws.hash]; !ok {
		return 0
	}
	delete(a.sessions, ws.hash)
	a.forget(ws)
	return 1
}

// cookieName is the session cookie's name. Browsers share cookies across a host's ports,
// so it carries the daemon's port: two daemons on one machine do not sign each other out.
func (s *Server) cookieName(r *http.Request) string {
	if isPublic(r) {
		return login.CookieName
	}
	if port := s.listenPort(); port != "" {
		return "shepherd_" + port
	}
	return "shepherd"
}

// listenPort is the port the daemon is listening on, "" before it is.
func (s *Server) listenPort() string {
	if a := s.addr.Load(); a != nil {
		if _, port, err := net.SplitHostPort(*a); err == nil {
			return port
		}
	}
	return ""
}

// listen binds the configured address. Sessions outlive a restart, but a cookie is named
// for its port, so when the port is left to the system (0) the port of the newest live
// session is tried first; if it is taken, any free port serves and those sessions wait
// out their expiry.
func (s *Server) listen(addr string) (net.Listener, error) {
	if host, port, err := net.SplitHostPort(addr); err == nil && port == "0" {
		if last := s.web.lastPort(); last != "" && last != "0" {
			if ln, err := net.Listen("tcp", net.JoinHostPort(host, last)); err == nil {
				return ln, nil
			}
		}
	}
	return net.Listen("tcp", addr)
}

// allowedHost says whether a request's Host header names this machine's loopback: a
// rebound DNS name, or anything else, is refused before it reaches a handler.
func (s *Server) allowedHost(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = strings.TrimSuffix(strings.TrimPrefix(hostport, "["), "]")
	}
	host = strings.ToLower(host)
	if host == "localhost" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return true
	}
	// The address the daemon is pinned to (daemon.listen, as it bound).
	if a := s.addr.Load(); a != nil {
		if h, _, err := net.SplitHostPort(*a); err == nil && strings.EqualFold(h, host) {
			return true
		}
	}
	return false
}

// sameOrigin says whether a request's Origin is the origin it was sent to.
func sameOrigin(r *http.Request) bool {
	if isPublic(r) {
		return publicOrigin(r)
	}
	return strings.EqualFold(r.Header.Get("Origin"), "http://"+r.Host)
}

// browserCheck refuses a cookie request that did not come from the daemon's own pages:
// another origin's Origin, a cross-site fetch, and a write without Origin or without
// the session's CSRF token.
func browserCheck(r *http.Request, ws *webSession) error {
	if o := r.Header.Get("Origin"); o != "" && !sameOrigin(r) {
		return fmt.Errorf("a request from %s cannot use this daemon's session", o)
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return errors.New("a request from another site cannot use this daemon's session")
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return nil
	}
	if r.Header.Get("Origin") == "" {
		return errors.New("a browser request that changes something must carry its Origin")
	}
	if got := r.Header.Get(api.CSRFHeader); subtle.ConstantTimeCompare([]byte(got), []byte(ws.csrf)) != 1 {
		return fmt.Errorf("missing or wrong %s header", api.CSRFHeader)
	}
	return nil
}

// webPrincipal is the browser session a request's cookie names, once it passes the
// browser checks. No cookie, or a dead session, is no principal; a live session from the
// wrong origin is an error.
func (s *Server) webPrincipal(r *http.Request) (principal, error) {
	c, err := r.Cookie(s.cookieName(r))
	if err != nil {
		return principal{}, nil
	}
	ws, ok := s.web.session(c.Value)
	if !ok {
		return principal{}, nil
	}
	if err := browserCheck(r, ws); err != nil {
		return principal{}, err
	}
	return principal{Role: RoleWeb, Human: true, web: ws}, nil
}

// slideWebSession keeps a session alive for person activity: a write that passes the
// browser checks pushes the expiry out, and the cookie's lifetime with it (a session's
// value never changes). Reads never do: a page polls them on timers, so a path cannot say
// whether a person is there. The page reports real input to webActive instead. The health
// path never slides: it takes no session, and a refused write to it is not activity.
func (s *Server) slideWebSession(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions ||
		r.URL.Path == api.PathWebSessionExtend || r.URL.Path == api.PathWebSessionActive ||
		r.URL.Path == healthPath {
		return
	}
	c, err := r.Cookie(s.cookieName(r))
	if err != nil {
		return
	}
	ws, ok := s.web.session(c.Value)
	if !ok || browserCheck(r, ws) != nil {
		return
	}
	if s.web.slide(ws) {
		s.setSessionCookie(w, r, c.Value, ws)
	}
}

// setSessionCookie sets the session cookie to last as long as the session does.
func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, val string, ws *webSession) {
	s.web.mu.Lock()
	left := ws.expires.Sub(s.web.clock())
	s.web.mu.Unlock()
	if isPublic(r) {
		http.SetCookie(w, login.Cookie(val, left))
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: s.cookieName(r), Value: val, Path: "/v1", MaxAge: max(int(left/time.Second), 1),
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
}

// webExtend answers POST /v1/web/session/extend: the person asks for more time. The
// browser checks (origin, CSRF) have passed; an expired session never gets here.
func (s *Server) webExtend(w http.ResponseWriter, r *http.Request) {
	s.webRenew(w, r, "extended", s.web.extend)
}

// webActive answers POST /v1/web/session/active: the page saw the person use it (a key,
// a click), so the session slides, at most once a minute. Polling never calls it.
func (s *Server) webActive(w http.ResponseWriter, r *http.Request) {
	s.webRenew(w, r, "slid", func(ws *webSession) (bool, bool, error) {
		moved := s.web.slide(ws)
		s.web.mu.Lock()
		defer s.web.mu.Unlock()
		return s.web.clock().Before(ws.expires), moved, nil
	})
}

// webRenew runs one of the two ways a browser keeps its session: it resolves the
// principal itself (browserGate routes here), with the origin and CSRF checks every
// browser write passes, and renews the cookie when the expiry moved.
func (s *Server) webRenew(w http.ResponseWriter, r *http.Request, what string, renew func(*webSession) (live, moved bool, err error)) {
	p, err := s.webPrincipal(r)
	if err != nil {
		writeError(w, http.StatusForbidden, err)
		return
	}
	if p.web == nil {
		writeError(w, http.StatusUnauthorized, errors.New("not signed in: run shepherd web for a sign-in link"))
		return
	}
	live, moved, err := renew(p.web)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("the session could not be extended: its new expiry was not saved"))
		return
	}
	if !live {
		writeError(w, http.StatusUnauthorized, errors.New("this session has ended: run shepherd web for a new sign-in link"))
		return
	}
	if moved {
		if c, err := r.Cookie(s.cookieName(r)); err == nil {
			s.setSessionCookie(w, r, c.Value, p.web)
		}
		s.Log.Debug("web session "+what, "expires", p.web.expires.UTC().Format(time.RFC3339))
	}
	s.webSessionInfo(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, p)))
}

// browserGate checks every request's Host, sets the headers every response carries, and
// sends a request to the sign-in exchange, the API (behind auth) or the web UI.
func (s *Server) browserGate(apiHandler http.Handler) http.Handler {
	ui := webui.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		// The public listener's guard has checked the Host against the public name.
		if !isPublic(r) && !s.allowedHost(r.Host) {
			writeError(w, http.StatusMisdirectedRequest, fmt.Errorf("host %q is not this daemon's; reach it at 127.0.0.1 or localhost", r.Host))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v1/") && r.Header.Get("Authorization") == "" {
			s.slideWebSession(w, r)
		}
		switch {
		case r.URL.Path == healthPath:
			// Liveness only: no token, session or CSRF, on either listener. The
			// loopback Host check above still ran; the public listener's guard ran
			// before this handler.
			h.Set("Cache-Control", "no-store")
			s.health(w, r)
		case s.accountRoute(w, r):
		case r.URL.Path == api.PathWebSignin && r.Method == http.MethodGet && isPublic(r):
			// Sessions on the public listener come from the login, never from a link.
			http.NotFound(w, r)
		case r.URL.Path == api.PathWebSignin && r.Method == http.MethodGet:
			s.webExchange(w, r)
		case r.URL.Path == api.PathWebSessionExtend && r.Method == http.MethodPost:
			h.Set("Cache-Control", "no-store")
			s.webExtend(w, r)
		case r.URL.Path == api.PathWebSessionActive && r.Method == http.MethodPost:
			h.Set("Cache-Control", "no-store")
			s.webActive(w, r)
		case r.URL.Path == "/v1" || strings.HasPrefix(r.URL.Path, "/v1/"):
			h.Set("Cache-Control", "no-store")
			apiHandler.ServeHTTP(w, r)
		default:
			ui.ServeHTTP(w, r)
		}
	})
}

// webSignin mints a one-time sign-in link (POST /v1/web/signin, operator only).
func (s *Server) webSignin(w http.ResponseWriter, r *http.Request) {
	var req api.WebSigninRequest
	if !decodeOptional(w, r, &req) {
		return
	}
	code, exp, err := s.web.mintCode(req.AllowSettings)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("web sign-in link issued", "expires", exp.Format(time.RFC3339), "allow_settings", req.AllowSettings)
	writeJSON(w, http.StatusOK, api.WebSignin{Path: api.PathWebSignin + "?code=" + url.QueryEscape(code), Expires: exp.UTC()})
}

// webExchange spends a sign-in link's code for a session cookie, and sends the browser on
// to the UI (GET /v1/web/signin?code=, no token). A link opened from another site is
// refused, so no page can sign the person in to a session it chose.
func (s *Server) webExchange(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", webui.CSP)
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "none" && site != "same-origin" {
		signinPage(w, http.StatusForbidden, "A sign-in link only works when you open it yourself, not from another page.")
		return
	}
	allowSettings, ok := s.web.spend(r.URL.Query().Get("code"))
	if !ok {
		s.Log.Warn("web sign-in refused: the link is unknown, used or expired")
		signinPage(w, http.StatusUnauthorized, "This sign-in link has expired or was already used. Run shepherd web for a new one.")
		return
	}
	// A browser signing in again leaves its old session behind: end it.
	if c, err := r.Cookie(s.cookieName(r)); err == nil {
		if old, ok := s.web.session(c.Value); ok {
			s.web.end(old)
		}
	}
	val, ws, err := s.web.start(s.listenPort(), allowSettings)
	if err != nil {
		s.fail(w, err)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: s.cookieName(r), Value: val, Path: "/v1", MaxAge: int(webSessionTTL / time.Second),
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
	s.Log.Info("web session started", "expires", ws.expires.UTC().Format(time.RFC3339), "allow_settings", allowSettings)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func signinPage(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	fmt.Fprintf(w, `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="color-scheme" content="light dark"><link rel="icon" href="data:,"><title>Shepherd: sign in</title></head>
<body><h1>Not signed in</h1><p>%s</p></body></html>
`, msg)
}

// webSessionInfo answers GET /v1/web/session: who the caller is, and for a browser its
// CSRF token, which it sends on every write. On the public listener it also names the
// session's user, for the page's "Signed in as" line.
func (s *Server) webSessionInfo(w http.ResponseWriter, r *http.Request) {
	p := principalOf(r.Context())
	out := api.WebSession{Role: p.Role}
	if p.web != nil {
		s.web.mu.Lock()
		out.CSRF, out.Expires, out.AllowSettings = p.web.csrf, p.web.expires.UTC(), p.web.allowSettings
		out.MaxExpires = p.web.created.Add(webSessionMaxAge).UTC()
		user := p.web.user
		s.web.mu.Unlock()
		if isPublic(r) {
			out.User = s.userName(r.Context(), user)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// userName is the name a user signs in with, or "" when the directory cannot say. A store
// that keeps no users has one person, the owner.
func (s *Server) userName(ctx context.Context, id int64) string {
	dir := s.users()
	if dir == nil {
		if id == auth.OwnerID {
			return auth.AccountName
		}
		return ""
	}
	u, err := dir.User(ctx, id)
	if err != nil {
		return ""
	}
	return u.Name
}

// webSignout ends the caller's own browser session and clears its cookie.
func (s *Server) webSignout(w http.ResponseWriter, r *http.Request) {
	p := principalOf(r.Context())
	if p.web == nil {
		writeError(w, http.StatusBadRequest, errors.New("not a browser session; end them all with DELETE "+api.PathWebSessions))
		return
	}
	n := s.web.end(p.web)
	if isPublic(r) {
		http.SetCookie(w, login.ClearCookie())
	} else {
		http.SetCookie(w, &http.Cookie{Name: s.cookieName(r), Value: "", Path: "/v1", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	}
	s.Log.Info("web session ended")
	writeJSON(w, http.StatusOK, api.WebSignedOut{Ended: n})
}

// webEndAll ends every browser session (DELETE /v1/web/sessions, operator only).
func (s *Server) webEndAll(w http.ResponseWriter, r *http.Request) {
	n := s.web.end(nil)
	s.Log.Info("web sessions ended", "count", n)
	writeJSON(w, http.StatusOK, api.WebSignedOut{Ended: n})
}
