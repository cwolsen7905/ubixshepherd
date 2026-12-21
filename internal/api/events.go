package api

import "github.com/ubixsys/ubixshepherd/internal/store"

// Event kinds: the closed set a client maps to one glyph and colour each. A feed
// item's raw kind (the store's) may grow; its event never leaves this set. The set only
// grows, and a value keeps its meaning:
//
//	lane_opened, lane_closed, run_started
//	run_ended          legacy: a run ended with no outcome in the kind (rows from before
//	                   the outcome kinds, and the daemon's recovery of a lost run)
//	run_passed         a run ended and succeeded
//	run_failed         a run ended and failed
//	run_interrupted    a run was stopped, or cut short by the daemon stopping
//	run_quota          the agent is out of quota; Shepherd holds its runs
//	commit             a run ended having made commits
//	gate               Shepherd's own check before a push: running, passed, failed, and
//	                   the push that follows
//	pipeline           the forge's pipeline only: pass, fail or hand-back (old rows that
//	                   described the gate stay pipeline)
//	report, decision_asked, decision_answered, request, request_attention,
//	question_asked     the front desk asked the person a question (Ref is the question)
//	question_answered  the person answered or skipped a desk question
//	plan               a next-up item was added, approved, deferred, dropped or finished
//	mr_approve         the person approved a merge request from the web
//	artifact           a run produced a file to read, or changed one (Ref is the artifact)
//	checks_approved    the person approved check files (Ref is the next-up item, if any)
//	checks_released    the person released approved check files, with the reason
//	keep_going         keep-going mode went on or off (with its reason), or took an
//	                   autonomous action, or handed a lane back
//	crook              Crook allowed a consequential action: a push or tag push
//	mr, budget, tag, release, config, desk_rotated
//	info               anything else, and any kind a newer daemon adds
const (
	EventLaneOpened       = "lane_opened"
	EventLaneClosed       = "lane_closed"
	EventRunStarted       = "run_started"
	EventRunEnded         = "run_ended"
	EventRunPassed        = "run_passed"
	EventRunFailed        = "run_failed"
	EventRunInterrupted   = "run_interrupted"
	EventRunQuota         = "run_quota"
	EventCommit           = "commit"
	EventGate             = "gate"           // Shepherd's own pre-push check and push
	EventReport           = "report"         // an agent's typed progress report
	EventDecisionAsked    = "decision_asked" // waits for the person
	EventDecisionAnswer   = "decision_answered"
	EventQuestionAsked    = "question_asked"    // the desk asked the person; waits for them
	EventQuestionAnswer   = "question_answered" // the person answered or skipped it
	EventRequest          = "request"           // between lanes, moving normally
	EventRequestAttention = "request_attention" // stuck or failed: the person or front desk must act
	EventMR               = "mr"                // a merge request opened, updated, merged or closed
	EventMRApprove        = "mr_approve"        // the person approved a merge request from the web
	EventPipeline         = "pipeline"          // the forge's pipeline: pass, fail or hand-back
	EventBudget           = "budget"
	EventTag              = "tag"
	EventRelease          = "release"
	EventPlan             = "plan"            // a next-up item added, approved, deferred, dropped or done
	EventArtifact         = "artifact"        // a run produced a file to read, or a new version of one
	EventChecksApproved   = "checks_approved" // the person approved check files
	EventChecksReleased   = "checks_released" // the person released approved check files
	EventConfig           = "config"
	EventDeskRotated      = "desk_rotated" // the front desk started a new session, seeded with a summary
	EventKeepGoing        = "keep_going"   // keep-going mode on, off, or an autonomous action
	EventCrook            = "crook"        // Crook allowed a consequential action: a push or tag push
	EventInfo             = "info"         // anything else, such as a session note
)

// eventKinds is the one place a store feed kind becomes an event.
var eventKinds = map[string]string{
	store.FeedLaneOpened:     EventLaneOpened,
	store.FeedLaneClosed:     EventLaneClosed,
	store.FeedRunStarted:     EventRunStarted,
	store.FeedRunEnded:       EventRunEnded,
	store.FeedRunPassed:      EventRunPassed,
	store.FeedRunFailed:      EventRunFailed,
	store.FeedRunInterrupted: EventRunInterrupted,
	store.FeedRunQuota:       EventRunQuota,
	store.FeedCommit:         EventCommit,
	store.FeedGate:           EventGate,
	store.FeedReport:         EventReport,
	store.FeedDecision:       EventDecisionAsked,
	store.FeedDecisionAnswer: EventDecisionAnswer,
	store.FeedQuestion:       EventQuestionAsked,
	store.FeedQuestionClosed: EventQuestionAnswer,
	store.FeedRequest:        EventRequest,
	store.FeedRequestRouted:  EventRequest,
	store.FeedRequestReplied: EventRequest,
	store.FeedRequestStuck:   EventRequestAttention,
	store.FeedRequestFailed:  EventRequestAttention,
	store.FeedMR:             EventMR,
	store.FeedPipeline:       EventPipeline,
	store.FeedBudget:         EventBudget,
	store.FeedTag:            EventTag,
	store.FeedRelease:        EventRelease,
	store.FeedPlan:           EventPlan,
	store.FeedMRApprove:      EventMRApprove,
	store.FeedArtifact:       EventArtifact,
	store.FeedChecksApproved: EventChecksApproved,
	store.FeedChecksReleased: EventChecksReleased,
	"config":                 EventConfig,      // the daemon's own kind (daemon.FeedConfig)
	"keep_going":             EventKeepGoing,   // the daemon's own kind (daemon.FeedKeepGoing)
	"crook":                  EventCrook,       // the daemon's own kind (daemon.FeedCrook)
	"desk_rotated":           EventDeskRotated, // the daemon desk's own kind (desk.FeedRotated)
}

// EventKind maps a store feed kind to its event; any kind not listed is EventInfo.
func EventKind(feedKind string) string {
	if e, ok := eventKinds[feedKind]; ok {
		return e
	}
	return EventInfo
}
