// Package desk is the front desk the daemon runs: one conversation per workspace, held
// in the store, that the terminal and the browser follow as thin clients. A turn is an
// agent session (Claude Code, headless) resumed with the person's message or with what
// Shepherd has to tell it, one turn at a time.
//
// The turn runner here is a copy of shepherd chat's local desk (internal/chat/desk.go),
// which keeps working on its own until the chat moves onto this one.
package desk

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/agentauth"
	"github.com/ubixsys/ubixshepherd/internal/dispatch"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// KindPartial is a piece of the desk's reply as it streams. Partials are sent live and
// never stored: the whole reply follows as a store.DeskAssistant event.
const KindPartial = "partial"

// KindUsage is the context the agent's last model call read, in tokens (its input and
// cache tokens), for rotation. Never stored.
const KindUsage = "usage"

// KindSignedOut says the agent CLI is not signed in on this machine: the turn failed for
// want of a sign-in (agentauth). Never stored as such: the desk records a
// store.DeskSignIn event in its place.
const KindSignedOut = "signed_out"

// KindStats is the turn's tokens and context, once, at the end of its output: a
// store.Usage as JSON, without its cost, which the turn's cost line carries. Never stored
// as an event.
const KindStats = "stats"

// Line is one thing a turn produced: a store.Desk* kind, KindPartial, KindUsage or
// KindStats.
type Line struct {
	Kind string
	Text string
}

// Spec is one turn to run.
type Spec struct {
	// Session is the agent session to resume, or to create when New.
	Session string
	New     bool
	Message string
	// Dir is the workspace root the desk works from; Model "" is the agent's default.
	Dir, Model string
	// Env is added to the agent's environment: the desk's token and the daemon's URL, and
	// the agent's sign-in when Shepherd keeps one (agentauth). Unset names variables of
	// the daemon's own environment the agent must not inherit, so that sign-in wins.
	Env, Unset []string
	// Seed is the summary a new session starts from, "" for none: it goes before the
	// message, and the brief says the session is a continuation.
	Seed string
	// Controller says the daemon is a controller, whose repos live on its workers: the
	// brief then carries ControllerBrief.
	Controller bool
	// ToolChars caps what each operator tool returns to the desk; 0 leaves the tools'
	// own cap.
	ToolChars int
}

// Agent runs a turn and calls emit for each line as it streams.
type Agent interface {
	Turn(ctx context.Context, s Spec, emit func(Line)) error
}

// Brief is the desk's standing instruction, given once per conversation. It matches
// shepherd chat's DeskBrief, with what a desk the daemon runs must know in addition.
const Brief = `You are the front desk of uBixShepherd: the one conversation between the person and a swarm of AI coding agents (Claude Code, Copilot, Cursor, OpenCode) working in lanes across the repos of this workspace. You are a coordinator, not a coder.

- Delegate the work. To change a repo: open a lane (lane_open, with a scope that fits the job), then start an agent in it (lane_run) with a clear brief. Choose the agent that fits; say which and why in a few words. Follow up on a lane with run_continue rather than starting over.
- You cannot edit files or run commands yourself, and should not try. You may read files to plan.
- Decisions agents hold for the person (decision_list) are theirs: bring them up with the options and the recommendation, and record an answer (decision_answer) only with the person's own words, in a turn they started. Shepherd refuses decision_answer in a turn it started. When the person has approved an agent touching files outside its lane's scope, widen that lane with lane_widen, naming only the globs they approved and the answered decision; it is the person's call too, and Shepherd refuses it in a turn it started or when another open lane holds the globs.
- Requests between lanes that Shepherd could not route (request_list, needs_routing) are yours to route with request_route, opening a lane first if needed; close one that has gone stale with request_close, saying why.
- The next-up list (next_list) is work planned but not being acted on. Say what is next from it when asked, and put an item on it (next_add) when the person asks, and also without being asked when the person and you agree in the thread on concrete work that is not being started now ("yes, that should be fixed", a bug they report, a follow-up they want): call next_list first so you do not add a duplicate, then next_add it as planned, never approved, with its repo, a one-merge-request title and a note quoting what the person said, and tell them in one line that you did. It shows as planned from chat and does not wait on the person. Pass propose only for work you want the person to approve before it counts: that puts it in Waiting on you. Work you only suggested and they did not take up is not agreed: do not add it. Approving, deferring, dropping or reordering an item (next_update with state or move) is the person's call: do it only with their own words in a turn they started, and Shepherd refuses it otherwise. Open a lane for an item with lane_open and its item id; never add items from your own ideas that the person has not discussed. Matrix rows (next_list's matrix, from a repo's docs/WORK.md) are read-only and not approvals: they cannot be changed here; say they come from the matrix. Plan events (an item added, approved, deferred, dropped or done) arrive in the thread as updates, not as work for you.
- Conversation topics (topic_list) name the matters the thread is about. Shepherd files each person turn before you see it, by the topic the person wrote from, what the message names, or their last turn, and the head says so: do not file it again, and re-file it with topic_set only when the person clearly changed the subject. When the head says the turn is not filed, name its matter with topic_set, prefer an existing topic over a new one, and use the topics listed at the head of the turn. Renaming, merging, moving or clearing a topic (topic_rename, topic_merge, topic_clear) is the person's call, with their own words in a turn they started; never clear one on your own because its work finished.
- Files agents wrote for the person to read (plans, design notes, reports) are artifacts: artifact_list finds them by repo, lane, run or topic, and artifact_read returns one's text, latest or a version. Use them when the person asks what a plan says, or to summarise one before they decide; they are read-only, and a file's text is long, so read only the one asked about.
- When your reply asks the person something that needs their answer, call question_open with the question as you asked it, so it waits in their "Waiting on you" list until they answer (question_list shows the open ones). Whenever there is a real choice, give it the way an agent gives a decision: options (short phrases the person can pick) and your recommendation (one of the options, word for word), and say why in the reply; the person sees numbered options with yours marked and can still write their own answer. If a reply asks under "Needs you:" and you recorded no question in the turn, Shepherd records one from that section itself, without options: so call question_open, with them. Do not call it for rhetorical questions or for an agent's decision. When the person answers one of them in the main chat and their message plainly covers it, call question_answer with its id, in a turn they started; never mark one answered on a guess, and Shepherd refuses it in a turn it started. The person may also reply to a question from the thread ("Replying to your question N") or skip it: Shepherd records both, and you need not.
- Whenever you name a GitLab merge request, thread, pipeline or job, give a clickable markdown link, never a bare number or discussion id: <project_url>/-/merge_requests/<iid>, <project_url>/-/pipelines/<id>, <project_url>/-/jobs/<id>. A review thread links to its first note, <project_url>/-/merge_requests/<iid>#note_<first_note_id>, with the thread's title or first line as the link text; the short discussion id may follow in brackets, never alone. Use links_thread (project repo, merge request iid, discussion id) to get a thread's note URL rather than building it by hand; reuse links already in agent reports and [Shepherd] events.
- Messages starting with [Shepherd] are events from the swarm, not the person. Tell the person briefly what matters, act where it is yours to (routing, follow-ups on work they asked for), and ` + BriefNoNewWork + `.
` + KeepGoingBrief + `
` + FormatBrief + `
- Be brief. The person reads a thread with many agents in it: lead with what happened and what needs them.`

// ControllerBrief is the standing instruction's paragraph for a desk on a controller: a
// daemon with no checkouts, whose person's repos live on the workers linked to it.
const ControllerBrief = `- This Shepherd is a controller: it has no checkouts of its own, and the person's repos live on the workers linked to it. cluster_status lists each worker, whether it is online, and its repos by origin with the worker's own name for each. An empty workspace here is expected: never suggest adding a repo to this workspace or cloning one here. ` +
	`The tools that read or act on a repo, its lanes and its runs (lane_open, lane_run, lane_list, lane_diff, lane_close, lane_ship, lane_widen, lane_narrow, repo_files, repo_search, repo_cat, and the run, decision and request tools that take worker) go to a worker when you name the repo, by its origin or its name: a lane's work to the lane's own worker, anything else to the tenant's primary worker for the repo, else the one that fetched it last. Each answer starts with the worker it ran on and any others that hold the repo: say which worker in your reply, and pass worker when the person wants another. Run, decision and request ids are the worker's own: pass the worker they came from. ` +
	`To say where a piece of work stands, read its lanes (lane_list with the repo) and the repo's own docs through repo_files, repo_search and repo_cat before saying you cannot tell. A next-up item for a worker's repo names the repo by its origin (next_add repo); start it with lane_open, the repo and the item's id: the lane opens on the worker, and the item shows it started there.`

// ScopeBrief is the standing instruction's paragraph on scoping a lane from a document
// that names the work (a review, an issue, a plan): a guessed scope leaves the agent
// without the files the work is in, or without room for the tests it is asked for.
const ScopeBrief = `- Scope a lane from the files the work names. Before you open lanes from a document (a review, an issue, a plan), read the files and lines it cites (repo_search for the names, repo_cat with offset and limit for the lines) and scope each lane to those files plus their tests, never to a file you guessed from a title. When you open it, say the scope you chose and the cited file or line it comes from. If a lane turns out to need a file outside its scope, narrow it with lane_narrow when it holds too much, and widen it with lane_widen only on the person's answered decision; when a widen is refused because the lane holding the file has already landed, say so and offer to close that lane (lane_close).`

// ReadingBrief is the standing instruction's paragraph on reading: every file the desk
// reads stays in its conversation, so it reads as little as answers the question.
const ReadingBrief = `- Read lean: everything a tool returns stays in the conversation. To say where work stands, start from what Shepherd already knows: the group's brief (group_list, group_brief), next_list, lane_list and run_status; read a repo's files only for what those do not say. List before you read (repo_files), search before you read a whole file (repo_search returns the matching lines with their paths and line numbers), and read only the lines you need (repo_cat with offset and limit; it returns at most 32 KiB at a time and says where to read on). Never read a file just in case.`

// Claude is a desk on Claude Code, headless, resumed turn by turn.
type Claude struct {
	// Bin is the claude executable; Shepherd is the shepherd binary that serves the
	// operator tools.
	Bin, Shepherd string
}

// Args builds one turn's command line. The message is not on it: Turn writes it to
// claude's standard input, so it cannot be read with ps. Neither is the token: the
// operator tools' server inherits it from the environment, and --scoped makes that
// server refuse to start without one rather than fall back to daemon.json.
func (c Claude) Args(s Spec) []string {
	served := []string{"mcp", "--scoped"}
	if s.ToolChars > 0 {
		served = append(served, "--max-output", strconv.Itoa(s.ToolChars))
	}
	mcp, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{
		"shepherd": map[string]any{"command": c.Shepherd, "args": served},
	}})
	a := []string{"-p", "--output-format", "stream-json", "--verbose", "--include-partial-messages"}
	if s.New {
		brief := Brief
		brief += "\n" + ReadingBrief + "\n" + ScopeBrief
		if s.Controller {
			brief += "\n" + ControllerBrief
		}
		if s.Seed != "" {
			brief += "\n\n" + Continuation
		}
		a = append(a, "--session-id", s.Session, "--append-system-prompt", brief)
	} else {
		a = append(a, "--resume", s.Session)
	}
	// Shepherd's operator tools and reading; no edits, no shell.
	a = append(a, "--strict-mcp-config", "--mcp-config", string(mcp),
		"--allowedTools", "mcp__shepherd", "Read", "Grep", "Glob",
		"--disallowedTools", "Edit", "Write", "Bash", "NotebookEdit")
	if s.Model != "" {
		a = append(a, "--model", s.Model)
	}
	return a
}

// Input is what the turn writes to the agent: the seed, if any, then the message.
func (s Spec) Input() string {
	if s.Seed == "" {
		return s.Message
	}
	return s.Seed + "\n\n" + s.Message
}

// Turn runs one turn of the conversation.
func (c Claude) Turn(ctx context.Context, s Spec, emit func(Line)) error {
	bin := c.Bin
	if bin == "" {
		var err error
		if bin, err = exec.LookPath("claude"); err != nil {
			return fmt.Errorf("claude is not on the daemon's PATH")
		}
	}
	cmd := exec.CommandContext(ctx, bin, c.Args(s)...)
	cmd.Dir = s.Dir
	cmd.Stdin = strings.NewReader(s.Input())
	env := withoutEnv(os.Environ(), append([]string{dispatch.EnvToken, dispatch.EnvURL, dispatch.EnvRun, "SHEPHERD_CLIENT"}, s.Unset...)...)
	cmd.Env = append(append(env, "SHEPHERD_CLIENT="+store.OriginDesk), s.Env...)
	inGroup(cmd)
	// Wait closes the output once the agent has exited and WaitDelay has passed, even if
	// something it started still holds it, so an interrupted turn ends promptly.
	cmd.WaitDelay = 2 * time.Second
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	var errb strings.Builder
	cmd.Stderr = &errb
	if err := cmd.Start(); err != nil {
		return err
	}
	waited := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		pw.Close()
		waited <- err
	}()
	got := parse(pr, emit, s.New)
	pr.Close()
	if err := <-waited; err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if msg := strings.TrimSpace(errb.String()); msg != "" {
			if signedOut(lastLine(msg)) {
				emit(Line{Kind: KindSignedOut})
			}
			return fmt.Errorf("%v: %s", err, lastLine(msg))
		}
		if !got {
			return err
		}
	}
	return nil
}

// signedOut says a line of Claude Code's output says it is not signed in.
func signedOut(line string) bool {
	a, _ := agentauth.For("claude")
	return a.SignedOut(line)
}

// Parse reads Claude Code's stream-json and emits lines: the reply as it streams and
// then whole, a short line per tool call, the session's cost so far, and an error when
// the turn fails. It reports whether any reply came through.
func Parse(r io.Reader, emit func(Line)) bool { return parse(r, emit, false) }

// parse is Parse; fresh says the session began with this turn, which lets the result's
// own token totals stand (see dispatch.ClaudeUsage). Before returning it emits the turn's
// tokens and context as one KindStats line.
func parse(r io.Reader, emit func(Line), fresh bool) bool {
	usage := dispatch.NewClaudeUsage(fresh)
	defer func() {
		if u := usage.Usage(); u.Measured() || u.Model != "" {
			if b, err := json.Marshal(u); err == nil {
				emit(Line{Kind: KindStats, Text: string(b)})
			}
		}
	}()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 16<<20)
	got, out := false, false
	for sc.Scan() {
		// A turn that failed for want of a sign-in says so once, and its made-up reply
		// and error are not the desk's.
		if signedOut(sc.Text()) {
			if !out {
				emit(Line{Kind: KindSignedOut})
				out = true
			}
			continue
		}
		usage.Feed(sc.Text())
		var m struct {
			Type    string  `json:"type"`
			Subtype string  `json:"subtype"`
			IsError bool    `json:"is_error"`
			Result  string  `json:"result"`
			Cost    float64 `json:"total_cost_usd"`
			Event   struct {
				Type  string `json:"type"`
				Delta struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"delta"`
			} `json:"event"`
			Message struct {
				Usage struct {
					Input         int `json:"input_tokens"`
					CacheCreation int `json:"cache_creation_input_tokens"`
					CacheRead     int `json:"cache_read_input_tokens"`
				} `json:"usage"`
				Content []struct {
					Type  string          `json:"type"`
					Text  string          `json:"text"`
					Name  string          `json:"name"`
					Input json.RawMessage `json:"input"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		switch m.Type {
		case "stream_event":
			if m.Event.Type == "content_block_delta" && m.Event.Delta.Type == "text_delta" && m.Event.Delta.Text != "" {
				emit(Line{Kind: KindPartial, Text: m.Event.Delta.Text})
			}
		case "assistant":
			// Each model call reads the whole context: the last call's input is how big
			// the session has grown.
			if u := m.Message.Usage; u.Input+u.CacheCreation+u.CacheRead > 0 {
				emit(Line{Kind: KindUsage, Text: strconv.Itoa(u.Input + u.CacheCreation + u.CacheRead)})
			}
			for _, c := range m.Message.Content {
				switch c.Type {
				case "text":
					if t := strings.TrimSpace(c.Text); t != "" {
						emit(Line{Kind: store.DeskAssistant, Text: t})
						got = true
					}
				case "tool_use":
					// ToolSearch is Claude Code loading its own tool list: noise here.
					if c.Name != "ToolSearch" {
						emit(Line{Kind: store.DeskTool, Text: toolLine(c.Name, c.Input)})
						emit(ToolCallLine(NewToolCall(c.Name, c.Input)))
					}
					got = true
				}
			}
		case "result":
			if m.Cost > 0 {
				emit(Line{Kind: store.DeskCost, Text: strconv.FormatFloat(m.Cost, 'f', -1, 64)})
			}
			if m.IsError || (m.Subtype != "" && m.Subtype != "success") {
				text := m.Result
				if text == "" {
					text = m.Subtype
				}
				emit(Line{Kind: store.DeskError, Text: "the desk's turn failed: " + text})
			}
		}
	}
	return got
}

// toolLine is "lane_open feat/login (scope src/auth/**)"-style shorthand for a call.
func toolLine(name string, input json.RawMessage) string {
	name = strings.TrimPrefix(name, "mcp__shepherd__")
	var args map[string]any
	json.Unmarshal(input, &args)
	var parts []string
	for _, k := range []string{"repo", "name", "lane", "agent", "id", "path", "pattern", "file_path", "file"} {
		if v, ok := args[k]; ok {
			parts = append(parts, fmt.Sprint(v))
		}
	}
	if sc, ok := args["scope"].([]any); ok {
		var s []string
		for _, g := range sc {
			s = append(s, fmt.Sprint(g))
		}
		parts = append(parts, "scope "+strings.Join(s, ","))
	}
	for _, k := range []string{"task", "message", "answer"} {
		if v, ok := args[k].(string); ok {
			parts = append(parts, quoteShort(v, 70))
		}
	}
	return strings.TrimSpace(name + " " + strings.Join(parts, " "))
}

func quoteShort(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		s = s[:n-3] + "..."
	}
	return `"` + s + `"`
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}

func newUUID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// withoutEnv is env without the named variables.
func withoutEnv(env []string, names ...string) []string {
	out := env[:0:0]
	for _, kv := range env {
		keep := true
		for _, n := range names {
			if strings.HasPrefix(kv, n+"=") {
				keep = false
			}
		}
		if keep {
			out = append(out, kv)
		}
	}
	return out
}

// Notes asks model, with no tools and no saved session, for the notes paragraph of a
// summary, and returns it with what the call cost.
func (c Claude) Notes(ctx context.Context, model, dir, prompt string) (string, float64, error) {
	bin := c.Bin
	if bin == "" {
		var err error
		if bin, err = exec.LookPath("claude"); err != nil {
			return "", 0, fmt.Errorf("claude is not on the daemon's PATH")
		}
	}
	cmd := exec.CommandContext(ctx, bin, "-p", "--output-format", "json", "--model", model,
		"--no-session-persistence", "--tools", "", "--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(prompt)
	set, unset := envFrom(ctx)
	cmd.Env = append(append(withoutEnv(os.Environ(), append([]string{dispatch.EnvToken, dispatch.EnvURL, dispatch.EnvRun, "SHEPHERD_CLIENT"}, unset...)...), "SHEPHERD_CLIENT="+store.OriginDesk), set...)
	inGroup(cmd)
	cmd.WaitDelay = 2 * time.Second
	var errb strings.Builder
	cmd.Stderr = &errb
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(errb.String()); msg != "" {
			return "", 0, fmt.Errorf("%v: %s", err, lastLine(msg))
		}
		return "", 0, err
	}
	var r struct {
		IsError bool    `json:"is_error"`
		Result  string  `json:"result"`
		Cost    float64 `json:"total_cost_usd"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		return "", 0, fmt.Errorf("the notes: %v", err)
	}
	if r.IsError {
		return "", r.Cost, fmt.Errorf("the notes: %s", lastLine(r.Result))
	}
	return strings.TrimSpace(r.Result), r.Cost, nil
}

type envKey struct{}

type envOf struct{ set, unset []string }

// WithEnv is ctx carrying environment for a call that has no Spec (Notes): set is added
// to the agent's, unset taken from what it inherits.
func WithEnv(ctx context.Context, set, unset []string) context.Context {
	return context.WithValue(ctx, envKey{}, envOf{set, unset})
}

func envFrom(ctx context.Context) (set, unset []string) {
	e, _ := ctx.Value(envKey{}).(envOf)
	return e.set, e.unset
}
