// Package daemon is Shepherd's long-running process. It owns the store and serves the
// HTTP API; nothing else touches the state.
package daemon

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/agentauth"
	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/api/runtimefile"
	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/convo"
	"github.com/ubixsys/ubixshepherd/internal/crook"
	"github.com/ubixsys/ubixshepherd/internal/desk"
	"github.com/ubixsys/ubixshepherd/internal/dispatch"
	"github.com/ubixsys/ubixshepherd/internal/fold"
	"github.com/ubixsys/ubixshepherd/internal/forge"
	"github.com/ubixsys/ubixshepherd/internal/groupbrief"
	"github.com/ubixsys/ubixshepherd/internal/paths"
	"github.com/ubixsys/ubixshepherd/internal/redact"
	"github.com/ubixsys/ubixshepherd/internal/reviewbot"
	"github.com/ubixsys/ubixshepherd/internal/store"
	"github.com/ubixsys/ubixshepherd/internal/update"
	"github.com/ubixsys/ubixshepherd/internal/version"
)

// Server serves the API over a store.
type Server struct {
	Store store.Store
	// OnListening, when set, is called once Run has written the runtime file, so clients
	// can reach the daemon.
	OnListening func()
	// questionMu orders the replies, skips and answers aimed at one desk question (see deskTurn).
	questionMu keyedMutex
	// Config is the config the daemon started with; read LiveConfig, which a reload
	// (SIGHUP) replaces.
	Config     config.Config
	ConfigPath string
	Token      string
	Log        *slog.Logger
	Fold       *fold.Fold
	Runner     *dispatch.Runner
	// Briefs reads group briefs kept as files (brief_source); its zero value works.
	Briefs      groupbrief.Reader
	briefWarnMu sync.Mutex
	// botReads reads the forge for the review bots page and caches the answer.
	botReads     reviewbot.Collector
	botReadsOnce sync.Once
	briefWarned  map[string]time.Time
	// Level is the level Log writes at, when it was opened with this one; a reload sets
	// it from daemon.log_level.
	Level     *slog.LevelVar
	started   time.Time
	stop      chan struct{}
	stopOnce  sync.Once
	sessMu    sync.Mutex
	sessLocks map[string]*sync.Mutex
	live      atomic.Pointer[config.Config]
	// local is the config of this daemon's own (its file and the default tenant's
	// settings), and ctrlHeld its controller's repo profiles by tenant (under ctrlMu),
	// which cap it into live (ctrlprofiles.go).
	local    atomic.Pointer[config.Config]
	ctrlMu   sync.Mutex
	ctrlHeld map[string]api.LinkProfiles
	reloadMu sync.Mutex
	// repoMu serialises adding and unmanaging repos.
	repoMu  sync.Mutex
	commits fold.CommitClock // lane commit times, for last activity
	// laneStall is the lane-stall check and what it has announced (see CheckLaneStalls).
	laneStallMu sync.Mutex
	laneStall   *LaneStall
	// DeskAgent runs the front desk's turns; nil is Claude Code. DeskGrace is how long
	// the desk still wakes after its last client leaves; 0 is the default.
	DeskAgent desk.Agent
	DeskGrace time.Duration
	// What runs in the background (see background): the front desk, the feed watcher,
	// and the streams following them.
	bgOnce, closeOnce        sync.Once
	quit, bgDone             chan struct{}
	desks                    *desk.Manager
	hub                      *feedHub
	deskStreams, feedStreams streamSlots
	// Home is the Shepherd home: the daemon id and a worker's link credential are kept
	// there. Run sets it from the runtime file's directory when it is empty.
	Home string
	// cluster is the controller's links and the worker's link (cluster.go, clusterlink.go).
	cluster clusterState
	// ClusterClient is the HTTP client a worker reaches its controller with; nil is the
	// default one, which trusts the system's roots. Tests set one that trusts a test
	// certificate.
	ClusterClient *http.Client
	// apiHandler is the API as Handler last built it, which a worker serves its
	// controller's calls on.
	apiHandler atomic.Pointer[http.Handler]
	// tokens are the scoped tokens minted since start; addr is where the API listens.
	tokens tokens
	addr   atomic.Pointer[string]
	// progress remembers what running runs are doing, briefly (progress.go).
	progress progressCache
	// web holds browser sign-in codes and sessions (web.go); sessions persist in the store.
	web webAuth
	// keep is keep-going mode's controller (keepgoing.go); keepDone ends with Close.
	keepOnce sync.Once
	keep     *KeepGoing
	keepDone chan struct{}
	// Updates is the release checker (update.go); nil is the default one, made on first
	// use. Tests set it to one pointed at a fake server.
	Updates    *update.Checker
	updateOnce sync.Once
	// Exe is the binary an upgrade replaces; "" is this process's own. Upgrade holds the
	// seams an upgrade test replaces (upgrade.go); the zero value is the real thing.
	Exe     string
	Upgrade UpgradeHooks
	upg     upgradeState
	// restartReq says Run stopped to be started again, on the binary now in place.
	restartReq atomic.Bool
	// reload is how the last config reload went (statusdetail.go).
	reload atomic.Pointer[reloadState]
	// QuotaHolds and ForgeWatch report what the runner and the forge watcher know, for
	// the status detail; nil leaves it out of the answer. They must not block.
	QuotaHolds func() []api.QuotaHold
	ForgeWatch func() api.ForgeWatch
	// signInKeeper keeps the agent sign-ins (agentsignin.go), made by signIns.
	signInMu     sync.Mutex
	signInKeeper *agentauth.Keeper
	// routes are the patterns Handler registered through guard, for the tests that walk
	// every route.
	routes []string
}

// NewServer returns a Server with a fresh random token.
func NewServer(st store.Store, cfg config.Config, cfgPath string, log *slog.Logger) (*Server, error) {
	tok, err := newToken()
	if err != nil {
		return nil, err
	}
	s := &Server{
		Store: st, Config: cfg, ConfigPath: cfgPath, Token: tok, Log: log,
		Fold:    &fold.Fold{Store: st, Config: cfg, ForgeFor: forge.For},
		started: time.Now().UTC(), stop: make(chan struct{}),
	}
	s.web.st = st
	s.web.warn = func(msg string, err error) { s.Log.Warn(msg, "err", err) }
	return s, nil
}

func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// LogLevelEnv names the environment variable that overrides daemon.log_level: debug,
// info, warn or error.
const LogLevelEnv = "SHEPHERD_LOG_LEVEL"

// LogLevel is the level the daemon logs at: LogLevelEnv's when it names one, else
// configured (daemon.log_level), else info.
func LogLevel(configured string) slog.Level {
	var l slog.Level
	if err := l.UnmarshalText([]byte(os.Getenv(LogLevelEnv))); err == nil {
		return l
	}
	if err := l.UnmarshalText([]byte(configured)); err == nil {
		return l
	}
	return slog.LevelInfo
}

// NewLogger returns a logger whose output is redacted before it is written, at the level
// LogLevelEnv sets, else info.
func NewLogger() *slog.Logger {
	return newLogger(os.Stderr, LogLevel(""))
}

// Handler is the API, behind token or browser-session authentication, and the web UI.
// Each route says which scoped roles may call it (see auth.go); the operator token may
// call every one. Every request must name a loopback host (web.go).
func (s *Server) Handler() http.Handler {
	s.background()
	mux := http.NewServeMux()
	s.routes = nil
	handle := func(pattern string, a access, h http.HandlerFunc) {
		s.routes = append(s.routes, pattern)
		mux.HandleFunc(pattern, guard(pattern, a, s.owned(pattern, h)))
	}
	const desk, worker, own, web = forDesk, forWorker, ownRun, forWeb
	handle("GET "+api.PathStatus, desk|worker, s.status)
	// The cluster (cluster.go). Reading it is the desk's and the browser's; adding,
	// revoking and joining are the person's. The enrolment takes no token (auth.go) and
	// the link takes a link credential only, so neither goes through guard.
	handle("GET "+api.PathCluster, desk, s.clusterGet)
	// The workers' routes are also served under their old prefix, /v1/cluster/members,
	// for one release.
	for _, p := range []string{api.PathClusterWorkers, api.PathClusterMembersOld} {
		handle("POST "+p, web, s.workerAdd)
		handle("POST "+p+"/{name}/revoke", web, s.workerAct("revoke"))
		handle("POST "+p+"/{name}/remove", web, s.workerAct("remove"))
		handle("POST "+p+"/{name}/confirm", web, s.workerAct("confirm"))
	}
	// Reading a worker's lanes, runs, decisions and requests through its link: the
	// desk's and the browser's, in the caller's tenant (clustercall.go).
	handle("GET "+api.PathClusterWorkers+"/{name}"+api.WorkerReadSuffix+"{path...}", desk, s.workerRead)
	// Acting on a worker through its link, as the person asking; which worker serves a
	// repo (clusteract.go).
	handle("POST "+api.PathClusterWorkers+"/{name}"+api.WorkerActSuffix+"{path...}", desk, s.workerActCall)
	handle("GET "+api.PathClusterRoute, desk, s.clusterRoute)
	handle("POST "+api.PathClusterJoin, operatorOnly, s.clusterJoin)
	mux.HandleFunc("POST "+api.PathClusterEnrol, s.clusterEnrol)
	mux.HandleFunc("GET "+api.PathClusterLink, s.clusterLink)
	// The release check's cached answer, and dismissing its notice: the person's, so not
	// the desk's and not a worker's (update.go).
	handle("GET "+api.PathUpdate, web, s.getUpdate)
	handle("POST "+api.PathUpdateDismiss, web, s.dismissUpdate)
	handle("POST "+api.PathUpdateUpgrade, web, s.upgradeUpdate)
	// The tenants (tenants.go): a browser lists its user's; making, renaming and removing
	// one is held to an owner of the default tenant by routeRules.
	handle("GET "+api.PathTenants, web, s.tenantList)
	handle("POST "+api.PathTenants, web, s.tenantAdd)
	handle("POST "+api.PathTenants+"/{slug}/rename", web, s.tenantRename)
	handle("POST "+api.PathTenants+"/{slug}/remove", web, s.tenantRemove)
	handle("GET "+api.PathWorkspaces, desk, s.listWorkspaces)
	handle("POST "+api.PathWorkspaces, operatorOnly, s.saveWorkspace)
	handle("POST "+api.PathWorkspaces+"/{id}/rename", operatorOnly, s.renameWorkspace)
	// Managing a repo is the person's call inside their own workspace: the desk may do
	// it for them, a worker never (an agent must not widen its own reach).
	handle("GET "+api.PathRepos, desk, s.listRepos)
	handle("POST "+api.PathRepos, desk, s.acted(s.describeAddRepos, s.addRepos))
	handle("POST "+api.PathRepos+"/{id}/unmanage", desk, s.acted(s.describeUnmanage, s.unmanageRepo))
	// A repo's files at a ref or a lane's HEAD, read-only (repofiles.go); a controller
	// reads its workers' through the link.
	handle("GET "+api.PathRepos+"/{id}"+api.RepoFilesSuffix, desk|web, s.repoFiles)
	handle("GET "+api.PathRepos+"/{id}"+api.RepoFileSuffix, desk|web, s.repoFile)
	handle("GET "+api.PathRepos+"/{id}"+api.RepoSearchSuffix, desk|web, s.repoSearch)
	handle("GET "+api.PathRepos+"/{id}"+api.RepoCommitsSuffix, desk|web, s.repoCommits)
	handle("GET "+api.PathRepos+"/{id}"+api.RepoLastCommitsSuffix, desk|web, s.repoLastCommits)
	handle("GET "+api.PathRepos+"/{id}"+api.RepoRefsSuffix, desk|web, s.repoRefs)
	handle("GET "+api.PathResolve, desk|worker, s.resolve)
	handle("POST "+api.PathShutdown, operatorOnly, s.shutdown)
	handle("POST "+api.PathDrain, operatorOnly, s.drain)
	handle("GET "+api.PathLanes, desk, s.listLanes)
	handle("POST "+api.PathLanes, desk, s.openLane)
	handle("POST "+api.PathLanes+"/{id}/close", desk, s.acted(s.describeCloseLane, s.closeLane))
	handle("POST "+api.PathLanes+"/{id}/scope", operatorOnly, s.rescopeLane)
	// Approving a merge request is the person's own click in the browser: the approve
	// route is refused to every token, the operator's included (see approveLane).
	handle("GET "+pathLaneApproval, web, s.laneApproval)
	handle("POST "+pathLaneApprove, web, s.acted(s.describeApproveLane, s.approveLane))
	handle("POST "+api.PathLanes+"/{id}/widen", desk, s.widenLane)
	handle("POST "+api.PathLanes+"/{id}/narrow", desk, s.narrowLane)
	// Approved check files: any client may read them (an agent should know what it may
	// not touch); approving and releasing are the person's, and the desk's only in a
	// turn they started, citing the decision in which they said so (checks.go).
	handle("GET "+api.PathChecks, desk|worker|web, s.listChecks)
	handle("POST "+api.PathChecksApprove, desk|web, s.approveChecks)
	handle("POST "+api.PathChecksRelease, desk|web, s.releaseChecks)
	handle("POST "+api.PathLanes+"/{id}/ship", desk, s.acted(s.describeShipLane, s.withRunner(s.shipLane)))
	// A transcript holds full tool input and output: the person's alone, never the desk's
	// or an agent's.
	handle("GET "+api.PathLanes+"/{id}/conversation", web, s.scoped(func(st store.Store) http.HandlerFunc { return api.LaneConversation(st, convo.Source{}) }))
	// What a lane holds against its base: a read of the worktree, redacted and bounded.
	// Not for a worker: an agent reads its own tree itself.
	handle("GET "+api.PathLanes+"/{id}/diff", desk|web, api.LaneDiff(s.Fold))
	handle("GET "+api.PathLanes+"/{id}/artifacts", desk|web, api.LaneArtifacts(s.Fold))
	handle("GET "+api.PathLanes+"/{id}/artifacts/content", desk|web, api.LaneArtifactContent(s.Fold))
	// The files of a lane's worktree or any repo ref: read-only, for the desk and browser.
	handle("GET "+api.PathLanes+"/{id}/files", desk|web, api.LaneFiles(s.Fold))
	handle("GET "+api.PathFoldGC, desk, s.foldGC)
	handle("POST "+api.PathPrePush, worker, s.prePush)
	// An agent records the gate on its own head here: the daemon runs the repo's
	// configured command, so the caller never supplies a result.
	handle("POST "+api.PathLanes+"/{id}/gate", worker, s.withRunner(s.gateLane))
	handle("POST /v1/repos/{id}/hook", operatorOnly, s.repoHook)
	handle("POST "+api.PathRuns, desk, s.acted(s.describeStart, s.withRunner(s.startRun)))
	handle("GET "+api.PathRuns, desk, s.listRuns)
	// Read-only history: closed lanes with their outcome and cost, and every run in a range.
	handle("GET "+api.PathHistoryLanes, desk, s.scoped(api.HistoryLanes))
	handle("GET "+api.PathHistoryRuns, desk, s.scoped(api.HistoryRuns))
	handle("GET "+api.PathRuns+"/{id}", desk|own, s.getRun)
	handle("GET "+api.PathRuns+"/{id}/log", desk|own, s.runLog)
	// A run's diagnoses are the person's and the desk's to read; no worker route, so an
	// agent cannot take a fix on its own run. fixRun keeps the desk to desk_ok fixes.
	handle("GET "+api.PathRuns+"/{id}/diagnoses", desk, s.listDiagnoses)
	handle("POST "+api.PathRuns+"/{id}/fix", desk, s.acted(s.describeFix, s.withRunner(s.fixRun)))
	handle("POST "+api.PathRuns+"/{id}/stop", desk, s.acted(s.describeStop, s.withRunner(s.stopRun)))
	handle("POST "+api.PathRuns+"/{id}/dismiss", desk, s.acted(s.describeDismiss(true), s.dismissRun(true)))
	handle("POST "+api.PathRuns+"/{id}/undismiss", desk, s.acted(s.describeDismiss(false), s.dismissRun(false)))
	handle("POST "+api.PathRuns+"/{id}/events", own, s.withRunner(s.addEvent))
	handle("GET "+api.PathRuns+"/{id}/events", desk|own, s.runEvents)
	handle("POST "+api.PathRuns+"/{id}/decisions", own, s.withRunner(s.addDecision))
	// An agent declares a file for the person to read; only the run itself may.
	handle("POST "+api.PathRuns+"/{id}/artifacts", own, s.withRunner(s.declareArtifact))
	handle("GET "+api.PathArtifacts, desk|web, s.listArtifacts)
	handle("GET "+api.PathArtifacts+"/{id}", desk|web, s.getArtifact)
	handle("GET "+api.PathArtifacts+"/{id}/content", desk|web, s.artifactContent)
	// The person's own calls: a change of intent, a pin, a move into the Shepherd
	// directory, a discard, and retention. Never the desk's or an agent's.
	handle("PATCH "+api.PathArtifacts+"/{id}", web, s.patchArtifact)
	handle("POST "+api.PathArtifacts+"/{id}/discard", web, s.discardArtifact)
	handle("POST "+api.PathArtifacts+"/gc", web, s.artifactGC)
	handle("POST "+api.PathRuns+"/{id}/requests", own, s.withRunner(s.addRequest))
	handle("GET "+api.PathDecisions, desk, s.listDecisions)
	// The desk may answer only in a turn the person started: answerDecision checks.
	handle("POST "+api.PathDecisions+"/{id}/answer", desk, s.acted(s.describeAnswer, s.personsAnswer(s.withRunner(s.answerDecision))))
	handle("GET "+api.PathFeed, desk, s.feed)
	handle("GET "+api.PathFeedStream, desk, s.feedStream)
	handle("POST "+api.PathFoldImport, operatorOnly, s.foldImport)
	handle("POST "+api.PathFoldView, operatorOnly, s.foldView)
	handle("POST "+api.PathFoldReview, desk, s.foldReview)
	handle("POST "+api.PathFoldRetire, operatorOnly, s.foldRetire)
	handle("POST "+api.PathSessionsImport, operatorOnly, s.importSessions)
	handle("GET "+api.PathSessions, desk, s.listSessions)
	handle("POST "+api.PathSessions+"/{id}/ask", desk, s.askSession)
	handle("GET "+api.PathTags, desk, s.listTags)
	// A worker reserves and releases for its own lane only: the handlers check.
	handle("POST "+api.PathTagsReserve, desk|worker, s.reserveTag)
	handle("POST "+api.PathTagsRelease, worker, s.releaseTag)
	handle("GET "+api.PathSpend, desk, s.spendToday)
	handle("GET "+api.PathUsage, desk, s.usageStats)
	handle("GET "+api.PathReviewBots, desk, s.reviewBots)
	handle("POST "+api.PathSpend, operatorOnly, s.withRunner(s.addSpend))
	handle("GET "+api.PathSettings+"/{key}", operatorOnly, s.getSetting)
	handle("PUT "+api.PathSettings+"/{key}", operatorOnly, s.putSetting)
	// The config editor. Never forDesk: the desk could widen its own autonomy. A save is
	// for a browser only when its session was signed in to allow it (configSave).
	handle("GET "+api.PathConfig, web, s.configDoc)
	handle("POST "+api.PathConfigPreview, web, s.configPreview)
	handle("PUT "+api.PathConfig, web, s.configSave)
	// The tenant's own settings (tenantsettings.go): never the desk's or an agent's, for
	// the same reason as the config file.
	handle("GET "+api.PathTenantSettings, web, s.tenantSettingsDoc)
	handle("POST "+api.PathTenantSettingsPreview, web, s.tenantSettingsPreview)
	handle("PUT "+api.PathTenantSettings, web, s.tenantSettingsSave)
	handle("POST "+api.PathTenantSettingsImport, web, s.tenantSettingsImport)
	// A group's brief is the person's: the desk drafts and reads it, and only the person
	// approves. No worker route: an agent suggests a change through ask_shepherd. Groups
	// were called projects: their routes are also served under /v1/projects, with a
	// Deprecation header, for one release.
	handle("GET "+api.PathUnassigned, desk, s.getUnassigned)
	handle("GET "+api.PathUnassignedWork, desk, s.getUnassignedWork)
	for _, p := range []string{api.PathGroups, api.PathLegacyProjects} {
		h := func(f http.HandlerFunc) http.HandlerFunc {
			if p == api.PathGroups {
				return f
			}
			return deprecatedRoute(api.PathLegacyProjects, api.PathGroups, f)
		}
		handle("GET "+p, desk, h(s.listGroups))
		handle("GET "+p+"/{name}", desk, h(s.getGroup))
		handle("GET "+p+"/{name}/work", desk, h(s.getGroupWork))
		handle("GET "+p+"/{name}/brief", desk, h(s.getBrief))
		handle("POST "+p+"/{name}/brief/draft", desk, h(s.draftBrief))
		handle("POST "+p+"/{name}/brief/approve", desk, h(s.personsApproval(s.approveBrief)))
	}
	// The next-up list: work planned but not being acted on. The desk reads and adds;
	// choosing a state or the order is the person's (personsNext). No worker route.
	// Keep-going mode: the desk may read it and turn it off; turning it on is the
	// person's, checked in the handler (keepGoing).
	handle("GET "+api.PathKeepGoing, desk, s.keepGoing)
	// Crook's verdict log, read only (docs/crook-why.md).
	handle("GET "+api.PathCrookVerdicts, desk, s.crookVerdicts)
	handle("GET "+api.PathCrookVerdicts+"/{id}", desk, s.crookWhy)
	handle("GET "+api.PathCrookRules, desk, s.crookRules)
	handle("POST "+api.PathKeepGoing, desk, s.keepGoing)
	handle("GET "+api.PathNext, desk, s.listNext)
	handle("GET "+api.PathWaiting, desk, s.waiting)
	// Desk questions (docs/desk-questions.md): the desk opens them and marks one answered
	// in a turn the person started; skipping is the person's (checked in the handler).
	handle("GET "+api.PathQuestions, desk, s.listQuestions)
	handle("POST "+api.PathQuestions, desk, s.openQuestion)
	handle("POST "+api.PathQuestions+"/{id}/answer", desk, s.answerQuestion)
	handle("POST "+api.PathQuestions+"/{id}/skip", desk, s.skipQuestion)
	handle("POST "+api.PathNext, desk, s.addNext)
	handle("GET "+api.PathNext+"/{id}", desk, s.getNext)
	handle("PATCH "+api.PathNext+"/{id}", desk, s.patchNext)
	// Conversation topics (docs/topics.md): the desk reads, creates and tags; renaming,
	// merging, moving, clearing and reopening are the person's (patchTopic). No worker route.
	handle("GET "+api.PathTopics, desk, s.listTopics)
	handle("POST "+api.PathTopics, desk, s.addTopic)
	handle("GET "+api.PathTopics+"/{id}", desk, s.getTopic)
	handle("PATCH "+api.PathTopics+"/{id}", desk, s.patchTopic)
	handle("GET "+api.PathRequests, desk, s.listRequests)
	handle("POST "+api.PathRequests+"/{id}/route", desk, s.acted(s.describeRoute, s.withRunner(s.routeRequest)))
	handle("POST "+api.PathRequests+"/{id}/close", desk, s.acted(s.describeCloseRequest, s.withRunner(s.closeRequest)))
	// The daemon's front desk: the person's alone, in the terminal or a browser
	// (api/desk.go).
	handle("POST "+api.PathDeskTurn, web, s.deskTurn)
	handle("GET "+api.PathDeskStream, web, s.deskStream)
	handle("GET "+api.PathDeskHistory, web, s.deskHistory)
	handle("GET "+api.PathDeskStatus, web, s.deskStatus)
	handle("POST "+api.PathDeskInterrupt, web, s.deskInterrupt)
	handle("POST "+api.PathDeskNew, web, s.deskNew)
	// Agent sign-ins (agentsignin.go): the desk may read their kind and time; keeping and
	// forgetting one are the person's, never the desk's. No route answers a kept value.
	handle("GET "+api.PathAgentSignIns, desk, s.agentSignIns)
	handle("POST /v1/agents/{agent}/signin", web, s.agentSignIn)
	handle("POST /v1/agents/{agent}/signout", web, s.agentSignOut)
	s.deskAttachRoutes(handle)
	// Browser sign-in and sessions (api/web.go, web.go). The link's exchange, a GET with
	// no token, is browserGate's.
	handle("POST "+api.PathWebSignin, operatorOnly, s.webSignin)
	handle("GET "+api.PathWebSession, web, s.webSessionInfo)
	handle("POST "+api.PathWebSignout, web, s.webSignout)
	handle("DELETE "+api.PathWebSessions, operatorOnly, s.webEndAll)
	// Anything else under /v1 is an API 404 in JSON, never the UI's HTML.
	mux.HandleFunc("/v1/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, fmt.Errorf("no endpoint %s %s", r.Method, r.URL.Path))
	})
	h := s.logRequests(s.browserGate(s.auth(mux)))
	// The worker serves its controller's calls on this same API (clustercall.go).
	s.apiHandler.Store(&h)
	return h
}

// withRunner refuses a request that needs agents when this server has no Runner (a
// server built for tests, or embedded without dispatch), rather than panicking.
func (s *Server) withRunner(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.Runner == nil {
			writeError(w, http.StatusServiceUnavailable, errors.New("this daemon does not run agents"))
			return
		}
		h(w, r)
	}
}

// statusWriter remembers the status a handler wrote.
type statusWriter struct {
	http.ResponseWriter
	code int
	// role is the caller's role, once auth knows it.
	role string
}

// Flush lets a streaming handler flush through the writer.
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Hijack lets the link's WebSocket take the connection over.
func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return http.NewResponseController(w.ResponseWriter).Hijack()
}

// Unwrap gives http.ResponseController the writer underneath.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) WriteHeader(code int) {
	w.code = code
	w.ResponseWriter.WriteHeader(code)
}

// slowRequest is how long a request may take before it is logged as a warning.
const slowRequest = 2 * time.Second

// requestLevel is how loudly a finished request is logged: a server error is an error,
// a client error or a slow request a warning, a successful change (POST, PUT, DELETE)
// info, and a successful read debug, since a client polling the feed makes several a
// second.
func requestLevel(method string, code int, took time.Duration) slog.Level {
	switch {
	case code >= 500:
		return slog.LevelError
	case code >= 400 || took > slowRequest:
		return slog.LevelWarn
	case method == http.MethodGet || method == http.MethodHead:
		return slog.LevelDebug
	}
	return slog.LevelInfo
}

// logRequests logs every request but the status probe each command makes first, so the
// daemon's log shows what each client asked and how it went. See requestLevel for what
// reaches the log at the default level.
func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, code: http.StatusOK}
		next.ServeHTTP(sw, r)
		if r.Method == http.MethodGet && r.URL.Path == api.PathStatus {
			return
		}
		took := time.Since(start)
		s.Log.Log(r.Context(), requestLevel(r.Method, sw.code, took), "request", "client", clientName(r),
			"method", r.Method, "path", r.URL.Path, "status", sw.code, "ms", took.Milliseconds(), "role", sw.role)
	})
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	wss, err := s.db(ctx).Workspaces(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := api.Status{
		Version: version.Version, DaemonID: s.DaemonID(), PID: os.Getpid(), Started: s.started,
		Store: s.db(ctx).Driver(), Config: s.ConfigPath, Workspaces: []api.WorkspaceSummary{},
	}
	for _, ws := range wss {
		repos, err := s.db(ctx).Repos(ctx, ws.ID)
		if err != nil {
			s.fail(w, err)
			return
		}
		sum := api.WorkspaceSummary{Workspace: ws, Repos: len(repos)}
		for _, rp := range repos {
			lanes, err := s.db(ctx).Lanes(ctx, rp.ID)
			if err != nil {
				s.fail(w, err)
				return
			}
			sum.Lanes += len(lanes)
		}
		out.Workspaces = append(out.Workspaces, sum)
	}
	if r.URL.Query().Get("detail") != "" && principalOf(ctx).Role != RoleWorker {
		d, err := s.statusDetail(ctx)
		if err != nil {
			s.fail(w, err)
			return
		}
		out.Detail = &d
	}
	out.Draining = s.draining()
	writeJSON(w, http.StatusOK, out)
}

// draining is the restart's wait for the status, nil when none is under way.
func (s *Server) draining() *api.Draining {
	if s.Runner == nil {
		return nil
	}
	d := s.Runner.Draining()
	if d == nil {
		return nil
	}
	return &api.Draining{Runs: d.Runs, Until: d.Until, Drained: d.Drained}
}

// maxDrainSeconds caps how long a restart may wait for the agents.
const maxDrainSeconds = 24 * 60 * 60

// drain answers POST /v1/drain: from now no run starts (a start is held and goes after
// the restart), and the agents going are given the timeout to finish, then stopped with
// their sessions kept.
func (s *Server) drain(w http.ResponseWriter, r *http.Request) {
	var req api.DrainRequest
	if !decode(w, r, &req) {
		return
	}
	if s.Runner == nil {
		writeError(w, http.StatusConflict, errors.New("this daemon runs no agents"))
		return
	}
	if req.TimeoutSeconds < 0 {
		writeError(w, http.StatusBadRequest, errors.New("timeout_seconds must not be negative"))
		return
	}
	if req.TimeoutSeconds > maxDrainSeconds {
		writeError(w, http.StatusBadRequest, fmt.Errorf("timeout_seconds must be at most %d (24 hours)", maxDrainSeconds))
		return
	}
	s.Runner.Drain(time.Duration(req.TimeoutSeconds) * time.Second)
	writeJSON(w, http.StatusAccepted, s.draining())
}

func (s *Server) listWorkspaces(w http.ResponseWriter, r *http.Request) {
	wss, err := s.db(r.Context()).Workspaces(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	out := []api.WorkspaceDetail{}
	for _, ws := range wss {
		repos, err := s.db(r.Context()).Repos(r.Context(), ws.ID)
		if err != nil {
			s.fail(w, err)
			return
		}
		out = append(out, api.WorkspaceDetail{Workspace: ws, Repos: repos})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) saveWorkspace(w http.ResponseWriter, r *http.Request) {
	var req api.SaveWorkspace
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := validateSave(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	ws, err := s.db(r.Context()).SaveWorkspace(r.Context(), store.Workspace{Name: req.Name, Path: req.Path}, req.Repos)
	if err != nil {
		s.fail(w, err)
		return
	}
	repos, err := s.db(r.Context()).Repos(r.Context(), ws.ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("workspace saved", "name", ws.Name, "path", ws.Path, "repos", len(repos))
	writeJSON(w, http.StatusOK, api.WorkspaceDetail{Workspace: ws, Repos: repos})
}

// validateSave checks a SaveWorkspace and canonicalises its paths. Every repo must sit
// inside the workspace, and its name must be its path relative to the workspace.
func validateSave(req *api.SaveWorkspace) error {
	if req.Name == "" || strings.ContainsAny(req.Name, `/\`) {
		return fmt.Errorf("workspace name %q: must be non-empty with no slashes", req.Name)
	}
	if !filepath.IsAbs(req.Path) {
		return fmt.Errorf("workspace path %q: must be absolute", req.Path)
	}
	root, err := paths.Canonical(req.Path)
	if err != nil {
		return err
	}
	req.Path = root
	for i := range req.Repos {
		rp := &req.Repos[i]
		if !filepath.IsAbs(rp.Path) {
			return fmt.Errorf("repo path %q: must be absolute", rp.Path)
		}
		if rp.Path, err = paths.Canonical(rp.Path); err != nil {
			return err
		}
		if rp.Path == root || !paths.Within(root, rp.Path) {
			return fmt.Errorf("repo %q is not inside workspace %s", rp.Path, root)
		}
		rel, _ := filepath.Rel(root, rp.Path)
		if rp.Name != filepath.ToSlash(rel) {
			return fmt.Errorf("repo name %q: must be its path in the workspace, %q", rp.Name, filepath.ToSlash(rel))
		}
	}
	return nil
}

func (s *Server) resolve(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	if !filepath.IsAbs(p) {
		writeError(w, http.StatusBadRequest, fmt.Errorf("path %q: must be absolute", p))
		return
	}
	res, err := Resolve(r.Context(), s.db(r.Context()), s.LiveConfig(), p)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// Resolve says which workspace, repo and lane a path belongs to, the way git finds
// .git: the deepest match wins at each level.
func Resolve(ctx context.Context, st store.Store, cfg config.Config, p string) (api.Resolution, error) {
	p, err := paths.Canonical(p)
	if err != nil {
		return api.Resolution{}, err
	}
	res := api.Resolution{Path: p}
	wss, err := st.Workspaces(ctx)
	if err != nil {
		return res, err
	}
	for i := range wss {
		ws := wss[i]
		if paths.Within(ws.Path, p) && (res.Workspace == nil || len(ws.Path) > len(res.Workspace.Path)) {
			res.Workspace = &ws
		}
	}
	if res.Workspace == nil {
		return res, nil
	}
	repos, err := st.Repos(ctx, res.Workspace.ID)
	if err != nil {
		return res, err
	}
	// A lane's worktree usually sits outside its repo, so check lanes of every repo.
	for i := range repos {
		rp := repos[i]
		lanes, err := st.Lanes(ctx, rp.ID)
		if err != nil {
			return res, err
		}
		for j := range lanes {
			l := lanes[j]
			if l.Worktree != "" && paths.Within(l.Worktree, p) && (res.Lane == nil || len(l.Worktree) > len(res.Lane.Worktree)) {
				res.Lane, res.Repo = &l, &rp
			}
		}
	}
	if res.Lane == nil {
		for i := range repos {
			rp := repos[i]
			if paths.Within(rp.Path, p) && (res.Repo == nil || len(rp.Path) > len(res.Repo.Path)) {
				res.Repo = &rp
			}
		}
	}
	if res.Repo != nil {
		prof := cfg.Profile(res.Repo.Name)
		res.Profile = &prof
	}
	return res, nil
}

func (s *Server) listLanes(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	wsID, err1 := strconv.ParseInt(r.URL.Query().Get("workspace_id"), 10, 64)
	if err1 != nil {
		writeError(w, http.StatusBadRequest, errors.New("workspace_id is required"))
		return
	}
	repoID, _ := strconv.ParseInt(r.URL.Query().Get("repo_id"), 10, 64)
	repos, err := s.db(ctx).Repos(ctx, wsID)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := []api.LaneView{}
	for _, rp := range repos {
		if repoID != 0 && rp.ID != repoID {
			continue
		}
		lanes, err := s.db(ctx).Lanes(ctx, rp.ID)
		if err != nil {
			s.fail(w, err)
			return
		}
		active, err := s.db(ctx).LaneActivity(ctx, rp.ID)
		if err != nil {
			s.fail(w, err)
			return
		}
		commits := s.commits.Times(ctx, rp.Path, lanes)
		heads := fold.BranchHeads(ctx, rp.Path, lanes)
		protected, err := s.Fold.Protected(ctx, rp.ID)
		if err != nil {
			s.fail(w, err)
			return
		}
		for _, l := range lanes {
			v := api.LaneView{Lane: l, Repo: rp.Name}
			// The store holds the last the forge said, so an unreachable forge keeps it.
			lf, err := s.db(ctx).LaneForge(ctx, l.ID)
			if err == nil && lf.MR != 0 {
				v.MR, v.MRURL, v.MRState = lf.MR, lf.MRURL, api.MRState(lf.MRState)
				v.Pipeline, v.PipelineStatus = lf.Pipeline, api.PipelineStatus(lf.PipelineStatus)
				v.Approved, v.RequireApproval = lf.Approved, lf.RequireApproval
				v.MRCreated, v.MRUpdated = timePtr(lf.MRCreated), timePtr(lf.MRUpdated)
				v.PipelineStarted, v.PipelineFinished = timePtr(lf.PipelineStarted), timePtr(lf.PipelineFinished)
			} else {
				lf = store.LaneForge{}
			}
			v.LastActivity, v.LastActivityBy = laneActivity(l, active[l.ID], commits[l.ID], lf)
			if l.State == store.LaneOpen {
				b := s.Fold.GateBadge(ctx, l.ID, heads[l.ID])
				v.Gate = &b
				v.Excluded = fold.ExcludedFrom(l.Scope, protected)
			}
			out = append(out, v)
		}
	}
	if err := s.attachLaneDiagnoses(ctx, out); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) openLane(w http.ResponseWriter, r *http.Request) {
	var body api.OpenLaneBody
	if !decode(w, r, &body) {
		return
	}
	req := body.OpenRequest
	if !s.ours(w, r, repoRef(req.RepoID), itemRef(body.Item), itemRef(req.ForItem)) {
		return
	}
	if body.Item != 0 && !s.gate(w, r, s.workspaceOfRepo(r, req.RepoID), KeepStartItem, 0) {
		return
	}
	if body.Item != 0 {
		if err := s.checkLaneItem(r.Context(), body.Item); err != nil {
			s.nextError(w, err)
			return
		}
	}
	req.Origin = s.fillOrigin(r, req.Origin)
	lane, err := s.Fold.Open(r.Context(), req)
	if err != nil {
		s.foldError(w, err)
		return
	}
	if repo, err := s.db(r.Context()).Repo(r.Context(), lane.RepoID); err == nil {
		note, err := s.linkLaneItem(r.Context(), lane.Lane, repo.Name, body.Item)
		if err != nil {
			s.Log.Warn("link a next item to its lane", "lane", lane.Name, "err", err)
		} else if note != "" {
			lane.Notes = append(lane.Notes, note)
		}
	}
	s.Log.Info("lane opened", "lane", lane.Name, "repo_id", lane.RepoID, "worktree", lane.Worktree, "origin", lane.Origin.String())
	s.db(r.Context()).AddFeed(r.Context(), store.FeedLaneOpened, fmt.Sprintf("lane %s opened via %s (scope %s)", lane.Name, lane.Origin.Surface(), strings.Join(lane.Scope, ", ")), lane.ID)
	s.refreshView(lane.RepoID)
	writeJSON(w, http.StatusOK, lane)
}

// fillOrigin completes what a client said about itself with what the daemon knows: the
// client its request named, the agent and session of the run it came from, and the
// front desk's session (the desk is resumed per turn, so it is the one in use). It never
// guesses: what nothing says stays empty.
func (s *Server) fillOrigin(r *http.Request, o store.Origin) store.Origin {
	if o.Via == "" {
		o.Via = r.Header.Get(api.ClientHeader)
	}
	ctx := r.Context()
	if o.Run != 0 {
		if run, err := s.db(ctx).Run(ctx, o.Run); err == nil {
			if o.Agent == "" {
				o.Agent = run.Agent
			}
			if o.Session == "" {
				o.Session = run.Session
			}
		} else {
			o.Run = 0 // not a run this daemon knows: do not point at one
		}
	}
	if p := principalOf(ctx); p.Role == RoleDesk {
		// The daemon's own desk: its token says which session it is.
		o.Via = store.OriginDesk
		if o.Session == "" {
			o.Session = p.Session
		}
	}
	if o.Via == store.OriginDesk && o.Session == "" {
		o.Session, _ = s.db(ctx).Setting(ctx, "desk.session")
	}
	return o
}

func (s *Server) closeLane(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var req api.CloseLane
	if !decode(w, r, &req) {
		return
	}
	res, err := s.Fold.Close(r.Context(), id, req.Force)
	if err != nil {
		s.foldError(w, err)
		return
	}
	s.Log.Info("lane closed", "lane", res.Lane.Name, "force", req.Force, "branch_deleted", res.BranchDeleted)
	s.db(r.Context()).AddFeed(r.Context(), store.FeedLaneClosed, fmt.Sprintf("lane %s closed", res.Lane.Name), res.Lane.ID)
	s.refreshView(res.Lane.RepoID)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) rescopeLane(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var req api.Rescope
	if !decode(w, r, &req) {
		return
	}
	lane, excluded, err := s.Fold.RescopeExcluding(r.Context(), id, req.Add, req.Remove)
	if err != nil {
		s.foldError(w, err)
		return
	}
	s.db(r.Context()).AddFeed(r.Context(), store.FeedLaneOpened, fmt.Sprintf("lane %s scope is now %s", lane.Name, strings.Join(lane.Scope, ", ")), lane.ID)
	s.refreshView(lane.RepoID)
	writeJSON(w, http.StatusOK, api.Rescoped{Lane: lane, Excluded: excluded})
}

func (s *Server) shipLane(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	res, err := s.Runner.Ship(r.Context(), id)
	if err != nil {
		s.foldError(w, err)
		return
	}
	s.Log.Info("lane ship", "lane", res.Lane, "pushed", res.Pushed, "mr", res.MR)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) gateLane(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	// A worker records the gate only on its own run's lane.
	own, err := s.workerLane(r)
	if err != nil {
		s.foldError(w, err)
		return
	}
	if own != nil && own.ID != id {
		writeError(w, http.StatusForbidden, fmt.Errorf("an agent runs the gate only on its own lane (%s)", own.Name))
		return
	}
	res, err := s.Fold.RunGate(r.Context(), id, filepath.Join(s.Runner.Dir, fmt.Sprintf("lane-%d.agent-gate-%d.log", id, time.Now().UnixNano())))
	if err != nil {
		s.foldError(w, err)
		return
	}
	s.Log.Info("lane gate", "lane", res.Lane, "sha", res.SHA, "passed", res.Passed)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) foldGC(w http.ResponseWriter, r *http.Request) {
	wsID, err := strconv.ParseInt(r.URL.Query().Get("workspace_id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, errors.New("workspace_id is required"))
		return
	}
	if !s.ours(w, r, wsRef(wsID)) {
		return
	}
	stale, err := s.Fold.GC(r.Context(), wsID)
	if err != nil {
		s.fail(w, err)
		return
	}
	if stale == nil {
		stale = []fold.Stale{}
	}
	writeJSON(w, http.StatusOK, stale)
}

func (s *Server) prePush(w http.ResponseWriter, r *http.Request) {
	var req api.PrePush
	if !decode(w, r, &req) {
		return
	}
	if !filepath.IsAbs(req.Path) {
		writeError(w, http.StatusBadRequest, fmt.Errorf("path %q: must be absolute", req.Path))
		return
	}
	res, err := Resolve(r.Context(), s.db(r.Context()), s.LiveConfig(), req.Path)
	if err != nil {
		s.fail(w, err)
		return
	}
	v, err := s.Fold.CheckPushTo(r.Context(), res.Lane, res.Repo, req.Path, req.Remote, req.Refs)
	if err != nil {
		s.fail(w, err)
		return
	}
	if v.Lane != "" {
		s.Log.Info("pre-push checked", "lane", v.Lane, "ok", v.OK, "problems", len(v.Problems))
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) repoHook(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var req api.RepoHook
	if !decode(w, r, &req) {
		return
	}
	repo, err := s.db(r.Context()).Repo(r.Context(), id)
	if err != nil {
		s.foldError(w, err)
		return
	}
	var st fold.HookState
	switch req.Action {
	case "status":
		st, err = fold.Hook(r.Context(), repo.Path)
	case "install":
		st, err = fold.InstallHook(r.Context(), repo.Path, s.Fold.Exe)
	case "uninstall":
		st, err = fold.UninstallHook(r.Context(), repo.Path)
	default:
		writeError(w, http.StatusBadRequest, fmt.Errorf("action %q: want install, uninstall or status", req.Action))
		return
	}
	if err != nil {
		s.foldError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) startRun(w http.ResponseWriter, r *http.Request) {
	var req dispatch.StartRequest
	if !decode(w, r, &req) {
		return
	}
	// A continue names the run, not the lane (shepherd run continue sends no lane_id):
	// the gate needs the run's lane, or it reads workspace 0's empty keep-going row.
	if !s.ours(w, r, laneRef(req.LaneID), runRef(req.Continue)) {
		return
	}
	laneID := req.LaneID
	if laneID == 0 && req.Continue != 0 {
		if prev, err := s.db(r.Context()).Run(r.Context(), req.Continue); err == nil {
			laneID = prev.LaneID
		}
	}
	// A controller runs no agent for a repo one of its workers serves (clusteract.go).
	if why := s.localStartRefused(r.Context(), laneID); why != "" {
		writeError(w, http.StatusConflict, errors.New(why))
		return
	}
	ws, _ := s.workspaceOfLane(r.Context(), laneID)
	if !s.gate(w, r, ws, KeepContinue, laneID) {
		return
	}
	run, err := s.Runner.Start(r.Context(), req)
	if errors.Is(err, dispatch.ErrQueued) {
		// Not refused: kept, and started after the restart.
		writeJSON(w, http.StatusAccepted, api.RunView{Held: err.Error()})
		return
	}
	if err != nil {
		s.foldError(w, err)
		return
	}
	view, err := s.runView(r.Context(), run)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) listRuns(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	laneID, _ := strconv.ParseInt(q.Get("lane_id"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	runs, err := s.db(r.Context()).Runs(r.Context(), laneID, q.Get("state"), limit)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := []api.RunView{}
	for _, run := range runs {
		v, err := s.runView(r.Context(), run)
		if err != nil {
			s.fail(w, err)
			return
		}
		out = append(out, v)
	}
	if err := s.attachDiagnoses(r.Context(), out, false); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getRun(w http.ResponseWriter, r *http.Request) {
	run, ok := s.pathRun(w, r)
	if !ok {
		return
	}
	v, err := s.runView(r.Context(), run)
	if err != nil {
		s.fail(w, err)
		return
	}
	switch u, err := s.db(r.Context()).RunUsage(r.Context(), run.ID); {
	case err == nil:
		v.Usage = &u
	case !errors.Is(err, store.ErrNotFound):
		s.fail(w, err)
		return
	}
	one := []api.RunView{v}
	if err := s.attachDiagnoses(r.Context(), one, true); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, one[0])
}

func (s *Server) runLog(w http.ResponseWriter, r *http.Request) {
	run, ok := s.pathRun(w, r)
	if !ok {
		return
	}
	offset, _ := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	data, next, err := dispatch.ReadLog(run.Log, offset, 64<<10)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		s.fail(w, err)
		return
	}
	done := run.State != store.RunRunning && len(data) < 64<<10
	writeJSON(w, http.StatusOK, api.RunLog{Data: string(data), Offset: next, Done: done})
}

func (s *Server) stopRun(w http.ResponseWriter, r *http.Request) {
	run, ok := s.pathRun(w, r)
	if !ok {
		return
	}
	var req api.StopRun
	if !decodeOptional(w, r, &req) {
		return
	}
	stop := s.Runner.Stop
	if req.ForRestart {
		stop = s.Runner.StopForRestart
	}
	if err := stop(r.Context(), run.ID); err != nil {
		s.foldError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, struct{}{})
}

// dismissRun marks a run dismissed from the board, or clears the mark. It changes no
// part of the run's record, and a run already in the asked state keeps its time.
func (s *Server) dismissRun(dismiss bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		run, ok := s.pathRun(w, r)
		if !ok {
			return
		}
		if (run.Dismissed != nil) != dismiss {
			var at *time.Time
			if dismiss {
				now := time.Now().UTC()
				at = &now
			}
			if err := s.db(r.Context()).DismissRun(r.Context(), run.ID, at); err != nil {
				if errors.Is(err, store.ErrConflict) {
					writeError(w, http.StatusConflict, err)
					return
				}
				s.foldError(w, err)
				return
			}
			var err error
			if run, err = s.db(r.Context()).Run(r.Context(), run.ID); err != nil {
				s.foldError(w, err)
				return
			}
		}
		v, err := s.runView(r.Context(), run)
		if err != nil {
			s.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, v)
	}
}

func (s *Server) addEvent(w http.ResponseWriter, r *http.Request) {
	run, ok := s.pathRun(w, r)
	if !ok {
		return
	}
	var e store.Event
	if !decode(w, r, &e) {
		return
	}
	e.RunID = run.ID
	e, err := s.Runner.Record(r.Context(), e)
	if err != nil {
		s.foldError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, e)
}

func (s *Server) runEvents(w http.ResponseWriter, r *http.Request) {
	run, ok := s.pathRun(w, r)
	if !ok {
		return
	}
	events, err := s.db(r.Context()).Events(r.Context(), run.ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	all, err := s.db(r.Context()).Decisions(r.Context(), "")
	if err != nil {
		s.fail(w, err)
		return
	}
	out := api.RunEvents{Events: nonNilEvents(events), Decisions: []store.Decision{}}
	for _, d := range all {
		if d.RunID == run.ID {
			out.Decisions = append(out.Decisions, d)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func nonNilEvents(e []store.Event) []store.Event {
	if e == nil {
		return []store.Event{}
	}
	return e
}

func (s *Server) addDecision(w http.ResponseWriter, r *http.Request) {
	run, ok := s.pathRun(w, r)
	if !ok {
		return
	}
	var d store.Decision
	if !decode(w, r, &d) {
		return
	}
	d.RunID = run.ID
	// The files named with the question are declared first, so a path that does not
	// exist is the agent's error and no question is held.
	paths := d.ArtifactPaths
	d.ArtifactPaths = nil
	for _, p := range paths {
		if _, _, _, err := s.Runner.DeclareArtifact(r.Context(), run.ID, p, "", ""); err != nil {
			s.foldError(w, err)
			return
		}
	}
	d, err := s.Runner.Ask(r.Context(), d)
	if err != nil {
		s.foldError(w, err)
		return
	}
	if err := s.Runner.LinkDecisionArtifacts(r.Context(), d, paths); err != nil {
		s.Log.Error("link decision artifacts", "decision", d.ID, "err", err)
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) addRequest(w http.ResponseWriter, r *http.Request) {
	run, ok := s.pathRun(w, r)
	if !ok {
		return
	}
	var q store.Request
	if !decode(w, r, &q) {
		return
	}
	q.FromRun = run.ID
	q, err := s.Runner.RequestHelp(r.Context(), q)
	if err != nil {
		s.foldError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, q)
}

func (s *Server) listRequests(w http.ResponseWriter, r *http.Request) {
	var states []string
	if st := r.URL.Query().Get("state"); st != "" {
		states = strings.Split(st, ",")
	}
	reqs, err := s.db(r.Context()).Requests(r.Context(), states...)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := []api.RequestView{}
	for _, q := range reqs {
		run, err := s.db(r.Context()).Run(r.Context(), q.FromRun)
		if err != nil {
			s.fail(w, err)
			return
		}
		v, err := s.runView(r.Context(), run)
		if err != nil {
			s.fail(w, err)
			return
		}
		out = append(out, api.RequestView{Request: q, FromAgent: run.Agent, FromLane: v.Lane, Repo: v.Repo})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) routeRequest(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var req api.Route
	if !decode(w, r, &req) {
		return
	}
	q, err := s.Runner.RouteRequest(r.Context(), id, req.Lane, req.Agent)
	if err != nil {
		s.foldError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, q)
}

func (s *Server) closeRequest(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var req api.CloseRequest
	if !decode(w, r, &req) {
		return
	}
	q, err := s.Runner.CloseRequest(r.Context(), id, req.Why)
	if err != nil {
		s.foldError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, q)
}

func (s *Server) foldImport(w http.ResponseWriter, r *http.Request) {
	var req api.FoldImport
	if !decode(w, r, &req) {
		return
	}
	if !s.ours(w, r, repoRef(req.RepoID)) {
		return
	}
	plan, err := s.Fold.ImportAdopt(r.Context(), req.RepoID, req.File, req.Apply, req.Adopt)
	if err != nil {
		s.foldError(w, err)
		return
	}
	if req.Apply {
		n := 0
		for _, it := range plan.Items {
			if it.Action == "import" {
				n++
			}
		}
		s.db(r.Context()).AddFeed(r.Context(), store.FeedLaneOpened, fmt.Sprintf("imported %d lane(s) from the coordination file", n), req.RepoID)
		s.refreshView(req.RepoID)
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *Server) foldReview(w http.ResponseWriter, r *http.Request) {
	var req api.FoldImport
	if !decode(w, r, &req) {
		return
	}
	if !s.ours(w, r, repoRef(req.RepoID)) {
		return
	}
	reviews, err := s.Fold.ReviewRepo(r.Context(), req.RepoID)
	if err != nil {
		s.foldError(w, err)
		return
	}
	if reviews == nil {
		reviews = []fold.Review{}
	}
	writeJSON(w, http.StatusOK, reviews)
}

func (s *Server) foldRetire(w http.ResponseWriter, r *http.Request) {
	var req api.FoldRetire
	if !decode(w, r, &req) {
		return
	}
	if !s.ours(w, r, repoRef(req.RepoID)) {
		return
	}
	rev, err := s.Fold.Retire(r.Context(), req.RepoID, req.Worktree)
	if err != nil {
		s.foldError(w, err)
		return
	}
	s.Log.Info("worktree retired", "worktree", rev.Worktree, "branch", rev.Branch)
	s.db(r.Context()).AddFeed(r.Context(), store.FeedLaneClosed, fmt.Sprintf("retired worktree %s (%s): %s; branch kept", filepath.Base(rev.Worktree), rev.Branch, rev.Why), req.RepoID)
	writeJSON(w, http.StatusOK, rev)
}

func (s *Server) foldView(w http.ResponseWriter, r *http.Request) {
	var req api.FoldView
	if !decode(w, r, &req) {
		return
	}
	repo, err := s.db(r.Context()).Repo(r.Context(), req.RepoID)
	if err != nil {
		s.foldError(w, err)
		return
	}
	view, err := s.Fold.RenderView(r.Context(), repo)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := api.FoldView{RepoID: repo.ID, View: view, File: s.LiveConfig().Profile(repo.Name).CoordFile}
	if req.Write {
		if out.File == "" {
			writeError(w, http.StatusConflict, fmt.Errorf("repo %s has no coord_file in its profile", repo.Name))
			return
		}
		if err := s.Fold.WriteView(r.Context(), repo.ID); err != nil {
			s.fail(w, err)
			return
		}
		out.Write = true
	}
	writeJSON(w, http.StatusOK, out)
}

// refreshView rewrites a repo's generated coordination view, when it has one, in the
// background: a view that cannot be written is logged, never a failed request.
func (s *Server) refreshView(repoID int64) {
	go func() {
		if err := s.Fold.WriteView(context.Background(), repoID); err != nil {
			s.Log.Error("write coordination view", "repo_id", repoID, "err", err)
		}
	}()
}

func (s *Server) importSessions(w http.ResponseWriter, r *http.Request) {
	var req api.SessionImport
	if !decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	wss, err := s.db(ctx).Workspaces(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := []api.SessionView{}
	for _, ws := range wss {
		repos, err := s.db(ctx).Repos(ctx, ws.ID)
		if err != nil {
			s.fail(w, err)
			return
		}
		for _, repo := range repos {
			if req.RepoID != 0 && repo.ID != req.RepoID {
				continue
			}
			roots := []string{repo.Path, repo.Path + "-worktrees"}
			if wr := s.LiveConfig().Profile(repo.Name).WorktreeRoot; wr != "" {
				if !filepath.IsAbs(wr) {
					wr = filepath.Join(filepath.Dir(repo.Path), wr)
				}
				roots = append(roots, wr)
			}
			found, err := convo.Scan(convo.ClaudeHome(), roots)
			if err != nil {
				s.fail(w, err)
				return
			}
			for _, f := range found {
				c := store.Conversation{ID: f.ID, Agent: f.Agent, RepoID: repo.ID, Dir: f.Dir, Title: f.Title,
					Branches: f.Branches, File: f.File, Started: f.Started, Last: f.Last}
				if err := s.db(ctx).PutConversation(ctx, c); err != nil {
					s.fail(w, err)
					return
				}
				out = append(out, api.SessionView{Conversation: c, Repo: repo.Name, InUse: convo.InUse(f.File)})
			}
			if len(found) > 0 {
				s.db(ctx).AddFeed(ctx, store.FeedSession, fmt.Sprintf("adopted %d conversation(s) from %s", len(found), repo.Name), repo.ID)
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) listSessions(w http.ResponseWriter, r *http.Request) {
	repoID, _ := strconv.ParseInt(r.URL.Query().Get("repo_id"), 10, 64)
	cs, err := s.db(r.Context()).Conversations(r.Context(), repoID)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := []api.SessionView{}
	for _, c := range cs {
		v := api.SessionView{Conversation: c, InUse: convo.InUse(c.File)}
		if repo, err := s.db(r.Context()).Repo(r.Context(), c.RepoID); err == nil {
			v.Repo = repo.Name
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) askSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req api.Ask
	if !decode(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Question) == "" {
		writeError(w, http.StatusBadRequest, errors.New("ask a question"))
		return
	}
	cs, err := s.db(r.Context()).Conversations(r.Context(), 0)
	if err != nil {
		s.fail(w, err)
		return
	}
	var c *store.Conversation
	for i := range cs {
		if cs[i].ID == id {
			c = &cs[i]
		}
	}
	if c == nil {
		writeError(w, http.StatusNotFound, fmt.Errorf("no adopted conversation %s", id))
		return
	}
	bin, err := exec.LookPath("claude")
	if err != nil {
		writeError(w, http.StatusConflict, errors.New("claude is not on the daemon's PATH"))
		return
	}
	// One question at a time per conversation: two at once would interleave in the session.
	lock := s.sessionLock(c.ID)
	if !lock.TryLock() {
		writeError(w, http.StatusConflict, fmt.Errorf("conversation %s is already answering a question", c.ID[:8]))
		return
	}
	defer lock.Unlock()
	a, err := convo.Ask(r.Context(), bin, *c, req.Question)
	if a.USD > 0 && s.Runner != nil {
		s.Runner.Spend(r.Context(), store.Spend{Source: "session", USD: a.USD})
	} else if a.USD > 0 {
		s.db(r.Context()).AddSpend(r.Context(), store.Spend{Day: dispatch.Today(), Source: "session", USD: a.USD})
	}
	if err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	s.db(r.Context()).AddFeed(r.Context(), store.FeedSession, fmt.Sprintf("asked conversation %s (%s): %s", c.ID[:8], clipText(c.Title, 50), clipText(req.Question, 120)), 0)
	writeJSON(w, http.StatusOK, a)
}

func (s *Server) sessionLock(id string) *sync.Mutex {
	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	if s.sessLocks == nil {
		s.sessLocks = map[string]*sync.Mutex{}
	}
	if s.sessLocks[id] == nil {
		s.sessLocks[id] = &sync.Mutex{}
	}
	return s.sessLocks[id]
}

func clipText(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len([]rune(s)) > n {
		return string([]rune(s)[:n-1]) + "…"
	}
	return s
}

func (s *Server) reserveTag(w http.ResponseWriter, r *http.Request) {
	var req api.Reserve
	if !decode(w, r, &req) || !s.ours(w, r, repoRef(req.RepoID), laneRef(req.LaneID)) {
		return
	}
	if lane, err := s.workerLane(r); err != nil {
		s.foldError(w, err)
		return
	} else if lane != nil && (req.LaneID != lane.ID || req.RepoID != lane.RepoID) {
		writeError(w, http.StatusForbidden, fmt.Errorf("an agent's token reserves only for its own lane, %s", lane.Name))
		return
	}
	res, err := s.Fold.Reserve(r.Context(), req.RepoID, req.LaneID, req.Bump)
	if errors.Is(err, store.ErrConflict) {
		writeError(w, http.StatusConflict, err)
		return
	}
	if err != nil {
		s.foldError(w, err)
		return
	}
	who := "no lane"
	if l, err := s.db(r.Context()).Lane(r.Context(), res.LaneID); err == nil {
		who = "lane " + l.Name
	}
	s.db(r.Context()).AddFeed(r.Context(), store.FeedTag, fmt.Sprintf("%s reserved for %s", res.Tag, who), res.ID)
	s.refreshView(res.RepoID)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) listTags(w http.ResponseWriter, r *http.Request) {
	repoID, err := strconv.ParseInt(r.URL.Query().Get("repo_id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, errors.New("repo_id is required"))
		return
	}
	rs, err := s.db(r.Context()).Reservations(r.Context(), repoID)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := []api.ReservationView{}
	for _, res := range rs {
		v := api.ReservationView{Reservation: res}
		if l, err := s.db(r.Context()).Lane(r.Context(), res.LaneID); err == nil {
			v.Lane = l.Name
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) releaseTag(w http.ResponseWriter, r *http.Request) {
	var req api.ReleaseTag
	if !decode(w, r, &req) || !s.ours(w, r, repoRef(req.RepoID)) {
		return
	}
	if lane, err := s.workerLane(r); err != nil {
		s.foldError(w, err)
		return
	} else if lane != nil && !s.reservedFor(r.Context(), req.RepoID, req.Tag, lane.ID) {
		writeError(w, http.StatusForbidden, fmt.Errorf("an agent's token releases only its own lane's reservations, and %s is not one of lane %s's", req.Tag, lane.Name))
		return
	}
	if err := s.Fold.ReleaseTag(r.Context(), req.RepoID, req.Tag); err != nil {
		s.foldError(w, err)
		return
	}
	s.db(r.Context()).AddFeed(r.Context(), store.FeedTag, req.Tag+" released", 0)
	s.refreshView(req.RepoID)
	writeJSON(w, http.StatusOK, req)
}

// reservedFor says whether tag is reserved in the repo for the lane.
func (s *Server) reservedFor(ctx context.Context, repoID int64, tag string, laneID int64) bool {
	rs, err := s.db(ctx).Reservations(ctx, repoID)
	if err != nil {
		return false
	}
	for _, res := range rs {
		if res.Tag == tag && res.LaneID == laneID {
			return true
		}
	}
	return false
}

func (s *Server) spendToday(w http.ResponseWriter, r *http.Request) {
	cfg := s.LiveConfig()
	total, by, err := dispatch.Spent(r.Context(), s.db(r.Context()), cfg)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := api.SpendToday{Day: dispatch.Today(), USD: total, BySource: by}
	if b := cfg.Daemon.Budget; b != nil {
		out.Budget = *b
	}
	if c := cfg.Daemon.CreditUSD; c != nil {
		out.CreditUSD = *c
	}
	writeJSON(w, http.StatusOK, out)
}

// usageStats answers GET /v1/usage for a range of local days, today by default.
func (s *Server) usageStats(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	from, to := q.Get("from"), q.Get("to")
	if from == "" {
		from = dispatch.Today()
	}
	if to == "" {
		to = dispatch.Today()
	}
	for _, day := range []string{from, to} {
		if _, err := time.Parse("2006-01-02", day); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Errorf("%q is not a day (want YYYY-MM-DD)", day))
			return
		}
	}
	if from > to {
		writeError(w, http.StatusBadRequest, fmt.Errorf("from %s is after to %s", from, to))
		return
	}
	st, err := s.db(r.Context()).UsageStats(r.Context(), from, to)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// reviewBots answers GET /v1/review-bots: what each configured review bot did, per repo,
// read from the forge (internal/reviewbot) and cached for a few minutes.
func (s *Server) reviewBots(w http.ResponseWriter, r *http.Request) {
	s.botReadsOnce.Do(func() {
		s.botReads.Forge = func(name string) (forge.Forge, error) {
			wss, err := s.db(context.Background()).Workspaces(context.Background())
			if err != nil {
				return nil, err
			}
			var all []reviewbot.Repo
			for _, ws := range wss {
				repos, err := s.db(context.Background()).Repos(context.Background(), ws.ID)
				if err != nil {
					return nil, err
				}
				for _, repo := range repos {
					all = append(all, reviewbot.Repo{Name: repo.Name, Remote: repo.Remote})
				}
			}
			remote, err := reviewbot.RemoteFor(all, name)
			if err != nil {
				return nil, err
			}
			return forge.For(remote)
		}
	})
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	writeJSON(w, http.StatusOK, s.botReads.Report(ctx, s.LiveConfig().ReviewBots, r.URL.Query().Get("refresh") == "1"))
}

// addSpend records what a client spent outside a run: the front desk's turns.
func (s *Server) addSpend(w http.ResponseWriter, r *http.Request) {
	var sp store.Spend
	if !decode(w, r, &sp) {
		return
	}
	if sp.Source == "" || sp.USD < 0 || sp.Credits < 0 {
		writeError(w, http.StatusBadRequest, errors.New("spend needs a source and amounts that are not negative"))
		return
	}
	if err := s.Runner.Spend(r.Context(), sp); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sp)
}

func (s *Server) feed(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
	if q.Get("after") == "latest" {
		last, err := s.db(r.Context()).LastFeed(r.Context())
		if err != nil {
			s.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, api.Feed{Items: []store.FeedItem{}, Events: []string{}, Last: last})
		return
	}
	items, err := s.db(r.Context()).Feed(r.Context(), after, 200)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := api.Feed{Items: []store.FeedItem{}, Events: []string{}, Last: after}
	if items != nil {
		out.Items = items
		out.Last = items[len(items)-1].ID
		for _, it := range items {
			out.Events = append(out.Events, api.EventKind(it.Kind))
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// Settings the daemon keeps for clients, by name; anything else is refused.
// dock.group and dock.collapsed are the chat dock's choices: grouping by group, and the
// collapsed groups as a JSON list of names.
var settingKeys = map[string]bool{"desk.session": true, "desk.agent": true, "desk.model": true, "dock.group": true, "dock.collapsed": true}

func (s *Server) getSetting(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if !settingKeys[key] {
		writeError(w, http.StatusNotFound, fmt.Errorf("no setting %q", key))
		return
	}
	v, err := s.db(r.Context()).Setting(r.Context(), key)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := api.Setting{Value: v}
	if key == "desk.model" {
		out.Configured = s.LiveConfig().Desk.Model
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) putSetting(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if !settingKeys[key] {
		writeError(w, http.StatusNotFound, fmt.Errorf("no setting %q", key))
		return
	}
	var v api.Setting
	if !decode(w, r, &v) {
		return
	}
	v.Value = strings.TrimSpace(v.Value)
	if key == "desk.model" && strings.ContainsAny(v.Value, " \t\n") {
		writeError(w, http.StatusBadRequest, fmt.Errorf("%q is not a model name", v.Value))
		return
	}
	v.Configured = ""
	if err := s.db(r.Context()).SetSetting(r.Context(), key, v.Value); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) listDecisions(w http.ResponseWriter, r *http.Request) {
	ds, err := s.db(r.Context()).Decisions(r.Context(), r.URL.Query().Get("state"))
	if err != nil {
		s.fail(w, err)
		return
	}
	out := []api.DecisionView{}
	for _, d := range ds {
		run, err := s.db(r.Context()).Run(r.Context(), d.RunID)
		if err != nil {
			s.fail(w, err)
			return
		}
		v, err := s.runView(r.Context(), run)
		if err != nil {
			s.fail(w, err)
			return
		}
		arts, err := s.db(r.Context()).DecisionArtifacts(r.Context(), d.ID)
		if err != nil {
			s.fail(w, err)
			return
		}
		out = append(out, api.DecisionView{Decision: d, Agent: run.Agent, Lane: v.Lane, Repo: v.Repo, Artifacts: arts})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) answerDecision(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var req api.Answer
	if !decode(w, r, &req) {
		return
	}
	// A scope approval widens the lane before the answer reaches the agent.
	d, err := s.Runner.AnswerThen(r.Context(), id, req.Answer, func(d store.Decision) { s.widenOnAnswer(r, d) })
	if err != nil {
		s.foldError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// deprecatedRoute serves h under an old prefix: the answer is the same, with a
// Deprecation header (RFC 9745) and a Link to the same path under the new prefix.
func deprecatedRoute(old, now string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Deprecation", "true")
		w.Header().Set("Link", "<"+now+strings.TrimPrefix(r.URL.Path, old)+`>; rel="successor-version"`)
		h(w, r)
	}
}

// personsApproval guards approving a group's brief. Like an answer it is the person's:
// an agent's token never reaches it (the route is not for workers), and the front desk
// records one only in a turn the person started.
func (s *Server) personsApproval(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.personsOnly(w, r, crook.ActionBriefApprove) {
			return
		}
		h(w, r)
	}
}

// maxBrief is the longest group brief the daemon takes: a few lines to a page.
const maxBrief = 16 << 10

// pathGroup is the configured group the path names, or a 404.
func (s *Server) pathGroup(w http.ResponseWriter, r *http.Request) (string, config.Group, bool) {
	name := r.PathValue("name")
	cfg := s.LiveConfig()
	if _, ok := cfg.Groups[name]; !ok {
		writeError(w, http.StatusNotFound, fmt.Errorf("no group %q in the configuration", name))
		return "", config.Group{}, false
	}
	return name, cfg.Group(name), true
}

// briefError answers a store refusal of a brief with 409 and a missing one with 404.
func (s *Server) briefError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, err)
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, err)
	default:
		s.fail(w, err)
	}
}

// getBrief reads a group's approved brief with its age, whether it is stale, the
// open draft and the declared caches.
func (s *Server) getBrief(w http.ResponseWriter, r *http.Request) {
	name, p, ok := s.pathGroup(w, r)
	if !ok {
		return
	}
	view, err := s.briefView(r.Context(), name, p)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// briefView is a group's brief as getBrief and the group view give it.
func (s *Server) briefView(ctx context.Context, name string, p config.Group) (api.BriefView, error) {
	view := api.BriefView{Group: name, MaxAge: p.MaxAge(), AgentsGet: BriefAgentsGet}
	// A brief kept as a file wins; the store's approved brief is the fallback.
	b, fromFile, err := s.approvedBrief(ctx, name, p)
	switch {
	case err == nil:
		now := time.Now().UTC()
		view.Approved, view.Age = &b.GroupBrief, b.Age(now)
		view.AgeText, view.Stale = "approved "+dispatch.AgeText(view.Age), b.Stale(now, view.MaxAge)
		view.Source = "store"
		if fromFile {
			view.Source, view.Commit, view.Ref = "file", b.commit, b.ref
			if src := p.BriefSource; src != nil && s.LiveConfig().Profile(src.Repo).Autonomy.Merge == config.Agent {
				view.Warning = "agents may merge in " + src.Repo + ", so a merge there is not necessarily a person's approval"
				s.warnBrief(name, view.Warning, nil)
			}
		}
	case !errors.Is(err, store.ErrNotFound):
		return view, err
	}
	d, err := s.db(ctx).PendingBrief(ctx, name)
	switch {
	case err == nil:
		view.Pending = &d
	case !errors.Is(err, store.ErrNotFound):
		return view, err
	}
	for _, c := range p.Caches {
		repo, recipe, _ := c.Recipe()
		view.Caches = append(view.Caches, api.BriefCache{Path: c.Path, Repo: repo, Recipe: recipe, Note: c.Note})
	}
	return view, nil
}

// draftBrief records a draft, redacted like other agent text. It is never given to an
// agent until the person approves it.
func (s *Server) draftBrief(w http.ResponseWriter, r *http.Request) {
	name, _, ok := s.pathGroup(w, r)
	if !ok {
		return
	}
	var req api.DraftBrief
	if !decode(w, r, &req) {
		return
	}
	text := strings.TrimSpace(redact.String(req.Text))
	switch {
	case text == "":
		writeError(w, http.StatusBadRequest, errors.New("a brief needs text"))
		return
	case len(text) > maxBrief:
		writeError(w, http.StatusBadRequest, fmt.Errorf("a brief is a few lines to a page; this is %d bytes, the limit is %d", len(text), maxBrief))
		return
	}
	// The desk is not the person: a draft it wrote is theirs to approve. What the person
	// types themselves is recorded as the operator's, so they can approve it.
	by := "operator"
	if principalOf(r.Context()).Role == RoleDesk {
		by = "desk"
	}
	b, err := s.db(r.Context()).SaveBriefDraft(r.Context(), name, text, by)
	if err != nil {
		s.briefError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, b)
}

// approveBrief approves the group's open draft with the person's words.
func (s *Server) approveBrief(w http.ResponseWriter, r *http.Request) {
	name, _, ok := s.pathGroup(w, r)
	if !ok {
		return
	}
	var req api.ApproveBrief
	if !decode(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Words) == "" {
		writeError(w, http.StatusBadRequest, errors.New("an approval is the person's own words"))
		return
	}
	ctx := r.Context()
	d, err := s.db(ctx).GroupBrief(ctx, req.ID)
	if err != nil {
		s.briefError(w, err)
		return
	}
	if d.Group != name {
		writeError(w, http.StatusConflict, fmt.Errorf("brief %d is for group %q, not %q", d.ID, d.Group, name))
		return
	}
	b, err := s.db(ctx).ApproveBrief(ctx, req.ID, "person")
	if err != nil {
		s.briefError(w, err)
		return
	}
	s.Log.Info("group brief approved", "group", name, "brief", b.ID, "drafted_by", b.DraftedBy, "words", redact.String(req.Words))
	writeJSON(w, http.StatusOK, b)
}

func (s *Server) pathRun(w http.ResponseWriter, r *http.Request) (store.Run, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return store.Run{}, false
	}
	run, err := s.db(r.Context()).Run(r.Context(), id)
	if err != nil {
		s.foldError(w, err)
		return run, false
	}
	return run, true
}

func (s *Server) runView(ctx context.Context, run store.Run) (api.RunView, error) {
	lane, err := s.db(ctx).Lane(ctx, run.LaneID)
	if err != nil {
		return api.RunView{}, err
	}
	repo, err := s.db(ctx).Repo(ctx, lane.RepoID)
	if err != nil {
		return api.RunView{}, err
	}
	return api.RunView{Run: run, Lane: lane.Name, Repo: repo.Name, Worktree: lane.Worktree}, nil
}

// foldError answers a refusal with 409 and its reason, a missing lane or repo with 404,
// and anything else as a failure.
func (s *Server) foldError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, fold.ErrRefused), errors.Is(err, dispatch.ErrRefused):
		writeError(w, http.StatusConflict, err)
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, err)
	default:
		s.fail(w, err)
	}
}

// decode reads a JSON body strictly, answering 400 itself when it cannot.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return false
	}
	return true
}

// shutdown asks Run to stop. The daemon then exits cleanly, which a service manager
// configured to restart on failure only leaves stopped.
func (s *Server) shutdown(w http.ResponseWriter, r *http.Request) {
	s.Log.Info("shutdown requested")
	writeJSON(w, http.StatusAccepted, struct{}{})
	s.stopOnce.Do(func() { close(s.stop) })
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	s.Log.Error("request failed", "err", err)
	writeError(w, http.StatusInternalServerError, err)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, api.Error{Error: redact.String(err.Error())})
}

// Run takes the home's lock, listens, writes the runtime file, serves until ctx is done
// or a shutdown is requested, then removes the runtime file. The lock makes a second
// daemon on the same home refuse to start, even when two start at the same moment.
//
// A SIGHUP reloads the config (ReloadConfig). Agents the daemon started are its to end:
// a stop ends them (Runner.Shutdown) and records their runs interrupted. A daemon that
// crashed or was killed could not, so the next one stops any it left running
// (ReapOrphans) before marking their runs interrupted (Runner.Recover).
func (s *Server) Run(ctx context.Context, runtimePath string) error {
	if s.Home == "" {
		s.Home = filepath.Dir(runtimePath)
	}
	lock, err := acquireLock(filepath.Join(filepath.Dir(runtimePath), "daemon.lock"))
	if err != nil {
		if rt, rerr := ReadRuntime(runtimePath); rerr == nil {
			return fmt.Errorf("a daemon is already running (pid %d at %s)", rt.PID, rt.Addr)
		}
		return fmt.Errorf("a daemon is already running (%v)", err)
	}
	defer lock.Close()
	s.migrateTenantSettings(ctx)
	s.startTenantSettings(ctx)
	s.loadProfiles(ctx)

	// Hosted mode: a bad daemon.public stops the start before anything listens. With none
	// configured this does nothing. The public listener opens when an account exists.
	pubL, err := s.startPublic(ctx, filepath.Dir(runtimePath))
	if err != nil {
		return err
	}
	defer pubL.Stop()

	ln, err := s.listen(s.LiveConfig().Daemon.Listen)
	if err != nil {
		return err
	}
	rt := api.Runtime{
		Addr: ln.Addr().String(), PID: os.Getpid(), Token: s.Token,
		Version: version.Version, Started: s.started,
	}
	// Listen for SIGHUP before the runtime file says where the daemon is, so a reload
	// sent as soon as it answers cannot kill it.
	reloadCtx, stopReload := context.WithCancel(ctx)
	reloadDone := watchReload(reloadCtx, s)
	defer func() { stopReload(); <-reloadDone }()
	if err := writeRuntime(runtimePath, rt); err != nil {
		ln.Close()
		return err
	}
	defer os.Remove(runtimePath)
	if s.OnListening != nil {
		s.OnListening()
	}

	s.addr.Store(&rt.Addr)
	// Log Crook's verdicts from here on; Runner.Recover below already asks it.
	defer s.startCrookLog(ctx)()
	if s.Runner != nil {
		// Each run's agent gets its own worker token, never the operator's.
		s.Runner.SetCredentials(s)
		if s.Runner.SignIn == nil {
			// And the sign-in kept for its user or tenant, if any (agentsignin.go).
			s.Runner.SignIn = s.AgentEnv
		}
		if s.Runner.ArtifactSnapshot == nil && s.Fold != nil {
			// A version a run's end records is copied at once, not at the next sweep.
			s.Runner.ArtifactSnapshot = s.Fold.SnapshotKnown
		}
		// Off unless a repo sets `widen: auto` (docs/config.md).
		s.wireAutoWiden()
		s.ReapOrphans(ctx)
		if err := s.Runner.Recover(ctx); err != nil {
			return err
		}
		go s.Runner.Route(context.Background()) // requests left waiting by a previous daemon
		defer func() {
			stopCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			s.Runner.Shutdown(stopCtx)
		}()
	}
	updateCtx, stopUpdates := context.WithCancel(ctx)
	defer stopUpdates()
	defer s.StartCluster(ctx)()
	s.startUpdateCheck(updateCtx)
	s.startUpgradeVerify(updateCtx)
	go s.checkLaneStallsEvery(updateCtx, laneStallEvery)
	defer s.clearOwnMarker()
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	defer s.Close()
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	if s.Runner != nil {
		// Runs a restart interrupted, and starts it held, go on once the daemon answers.
		go func() {
			if err := s.Runner.ResumeRestarted(context.Background()); err != nil {
				s.Log.Error("resume after restart", "err", err)
			}
		}()
	}
	s.Log.Info("shepherd daemon listening", "addr", rt.Addr, "version", rt.Version)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	case <-s.stop:
	}
	s.Log.Info("shepherd daemon stopping")
	// End the streams and the desk's turn first: a stream would hold Shutdown open.
	s.Close()
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(shutdown)
}

// laneStallEvery is how often the daemon looks for stalled lanes. The stall threshold is
// hours, so a pass every few minutes is plenty.
const laneStallEvery = 5 * time.Minute

// checkLaneStallsEvery runs CheckLaneStalls each interval until ctx ends. The first pass
// waits one interval, so a daemon that is starting is not also reading every lane's git.
func (s *Server) checkLaneStallsEvery(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.CheckLaneStalls(ctx)
		}
	}
}

// ReadRuntime reads a daemon's runtime file. It is runtimefile.Read, kept here for callers
// that already import the daemon.
func ReadRuntime(path string) (api.Runtime, error) { return runtimefile.Read(path) }

// writeRuntime writes the file readable by its owner only, since it holds the token, and
// atomically, so a client never reads half of it.
func writeRuntime(path string, rt api.Runtime) error {
	b, err := json.MarshalIndent(rt, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".daemon-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil && !errors.Is(err, errors.ErrUnsupported) {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Alive reports whether the daemon described by rt answers.
func Alive(rt api.Runtime) bool {
	c := http.Client{Timeout: time.Second}
	req, err := http.NewRequest(http.MethodGet, "http://"+rt.Addr+api.PathStatus, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+rt.Token)
	resp, err := c.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}
