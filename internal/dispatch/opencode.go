package dispatch

// The OpenCode adapter: `opencode run` headless, on a local model or a hosted one.
// How it differs from the other adapters:
//
//   - The prompt goes on standard input (`opencode run` with no message argument reads
//     it), never on the command line and never in a file.
//   - OpenCode has no config-path flag, and the person's own config and the repo's
//     opencode.json must not carry Shepherd's permissions. The run's config (provider,
//     permissions, worker tools) goes in OPENCODE_CONFIG_CONTENT, which OpenCode layers
//     over the files it finds. Nothing is written to the worktree or to the person's
//     home, and the variable is in the run's environment only (Adapter.Env).
//   - The session id is in every JSON event, so it is read from the output; a run is
//     resumed with -s.
//   - The brief's note differs by the run's model (NoteFor): a local model keeps
//     the small-model limits, a hosted one gets the standard rules, tests included.
//   - The version is pinned to the major the adapter was tested with, checked each time
//     the adapter is looked up (AdapterFor), so every run, a resumed one too, is refused
//     with a message when the installed opencode is another major.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/paths"
)

const (
	// openCodeMajor is the major version the adapter was written and checked against.
	openCodeMajor = 1
	// openCodeTested is the full version of that check, for messages.
	openCodeTested = "1.18.35"
	// openCodeEnvVar carries a run's config; OpenCode reads it as inline JSON.
	openCodeEnvVar = "OPENCODE_CONFIG_CONTENT"
	// openCodeLocal names the provider a model with none is run under when the config
	// gives an endpoint.
	openCodeLocal = "local"
)

// OpenCodeHost is what the OpenCode adapter needs from the machine: its settings, the
// version probe, and the probe's remembered answers. A Runner holds one and hands it to
// the adapter through Opts, so tests inject fakes instead of swapping globals. A nil
// host, and any nil field, behaves as on a real machine (without remembering versions).
type OpenCodeHost struct {
	// Settings is the machine's opencode configuration. Nil reads config.yaml each time,
	// so a change applies to the next run.
	Settings func() config.OpenCode
	// Probe asks the executable its version. Nil runs `bin --version`.
	Probe func(bin string) (string, error)
	// IdleLimit is the idle limit of a run. Nil uses the settings' own.
	IdleLimit func() time.Duration

	mu   sync.Mutex
	seen map[string]string // path, size and mtime -> version
}

func (h *OpenCodeHost) settings() config.OpenCode {
	if h != nil && h.Settings != nil {
		return h.Settings()
	}
	home, err := paths.Home()
	if err != nil {
		return config.OpenCode{}
	}
	c, err := config.Load(paths.Layout{Home: home}.Config())
	if err != nil {
		return config.OpenCode{}
	}
	return c.OpenCode
}

func (h *OpenCodeHost) idle() time.Duration {
	if h != nil && h.IdleLimit != nil {
		return h.IdleLimit()
	}
	return h.settings().Idle()
}

// openCodeBin finds the executable: opencode.bin, else PATH, else the standalone
// installer's ~/.opencode/bin. "" when there is none.
func openCodeBin(s config.OpenCode) string {
	if s.Bin != "" {
		return s.Bin
	}
	if p, err := exec.LookPath("opencode"); err == nil {
		return p
	}
	if home, err := os.UserHomeDir(); err == nil {
		p := filepath.Join(home, ".opencode", "bin", "opencode")
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

// openCodeVersionRE finds the version in `opencode --version`'s output, bare (1.19.6) or
// with a v (opencode v2.0.20). A \b alone cannot start the match after a v.
var openCodeVersionRE = regexp.MustCompile(`(?:^|[^\w.]|\bv)(\d+)\.(\d+)\.(\d+)\b`)

// openCodeProbe runs the executable's `--version`.
func openCodeProbe(bin string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "--version").Output()
	if err != nil {
		return "", fmt.Errorf("opencode --version (%s): %w", bin, err)
	}
	m := openCodeVersionRE.FindStringSubmatch(string(out))
	if m == nil {
		return "", fmt.Errorf("opencode --version (%s) printed %q, which is not a version", bin, strings.TrimSpace(string(out)))
	}
	return m[1] + "." + m[2] + "." + m[3], nil
}

// version runs `bin --version`, remembering the answer for as long as the file is
// unchanged.
func (h *OpenCodeHost) version(bin string) (string, error) {
	probe := openCodeProbe
	if h != nil && h.Probe != nil {
		probe = h.Probe
	}
	if h == nil {
		return probe(bin)
	}
	key := bin
	if st, err := os.Stat(bin); err == nil {
		key = fmt.Sprintf("%s|%d|%d", bin, st.Size(), st.ModTime().UnixNano())
	}
	h.mu.Lock()
	v, ok := h.seen[key]
	h.mu.Unlock()
	if ok {
		return v, nil
	}
	v, err := probe(bin)
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	if h.seen == nil {
		h.seen = map[string]string{}
	}
	h.seen[key] = v
	h.mu.Unlock()
	return v, nil
}

// check refuses an opencode of another major version than the one tested.
func (h *OpenCodeHost) check(bin string) (string, error) {
	v, err := h.version(bin)
	if err != nil {
		return "", err
	}
	var major int
	fmt.Sscan(v, &major) // the leading digits; the version matched the pattern above
	if major != openCodeMajor {
		return v, fmt.Errorf("opencode %s (%s) is not supported: Shepherd's adapter was tested with %d.x (%s), and a newer major may change the flags and the JSON events it relies on. Install a %d.x opencode, or point opencode.bin at one",
			v, bin, openCodeMajor, openCodeTested, openCodeMajor)
	}
	return v, nil
}

// adapter completes the adapter for this machine: the executable it found, which the
// runner then looks up as given, and the version check. With no opencode installed it is
// left as is, so the runner says opencode is not installed.
func (h *OpenCodeHost) adapter(ad Adapter) (Adapter, error) {
	bin := openCodeBin(h.settings())
	if bin == "" {
		return ad, nil
	}
	if _, err := h.check(bin); err != nil {
		return ad, err
	}
	ad.Bin = bin
	return ad, nil
}

// openCodeArgs is the headless command line, without the prompt.
func openCodeArgs(o Opts) []string {
	// --pure: no external plugins. No --auto: the permission block in the run's config
	// says what is allowed, and anything it does not allow is refused rather than
	// approved by default.
	a := []string{"run", "--format", "json", "--pure"}
	if o.Resume {
		a = append(a, "-s", o.Session)
	}
	s := o.OpenCode.settings()
	if m := openCodeModel(o.Model, s.Endpoint != ""); m != "" {
		a = append(a, "-m", m)
	}
	// The runner also starts the process in the worktree; --dir says it again so the
	// session's directory never depends on the process's.
	if o.Worktree != "" {
		a = append(a, "--dir", o.Worktree)
	}
	return a
}

// openCodeModel is the -m value: provider/model. With an endpoint configured the
// provider is Shepherd's, and a bare model name runs under "local".
func openCodeModel(model string, haveEndpoint bool) string {
	if model == "" {
		return ""
	}
	if haveEndpoint && !strings.Contains(model, "/") {
		return openCodeLocal + "/" + model
	}
	return model
}

// openCodeLocalModel says whether a model runs on the local endpoint, and its id there:
// a bare name, or the name after "local/". The id is kept whole, so a model whose own
// name has a slash is not cut again. An empty model is local, with no id.
func openCodeLocalModel(model string) (string, bool) {
	if rest, ok := strings.CutPrefix(model, openCodeLocal+"/"); ok {
		return rest, true
	}
	return model, !strings.Contains(model, "/")
}

// openCodeRunEnv is the run's environment: its config, in OPENCODE_CONFIG_CONTENT.
func openCodeRunEnv(o Opts) []string {
	return []string{openCodeEnvVar + "=" + openCodeConfig(o, o.OpenCode.settings())}
}

// kv is one JSON object member; objects are built in order because OpenCode's
// permission rules are evaluated last match wins.
type kv struct {
	k string
	v any
}

type obj []kv

func (o obj) MarshalJSON() ([]byte, error) {
	var b strings.Builder
	b.WriteByte('{')
	for i, e := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		k, err := json.Marshal(e.k)
		if err != nil {
			return nil, err
		}
		v, err := json.Marshal(e.v)
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return []byte(b.String()), nil
}

// openCodeExternal is the external_directory rule: everything outside the project is
// denied, and the lane's worktree is allowed by exact path. OpenCode 1.18.35 counts a linked
// git worktree as external even when it is the working directory, so without the allow
// it refuses even the worktree's own files, and the model then reaches for the main checkout.
// Rules are last match wins, so the allows follow the deny. Both the path as given and
// its symlink-resolved form are allowed, since OpenCode compares the path it is handed.
// readOnly are further paths the run may read (see openCodeReadPaths); the rule cannot say
// read-only, so openCodeEditRule denies editing them.
func openCodeExternal(worktree string, readOnly []string) any {
	if worktree == "" {
		return "deny"
	}
	r := obj{{"*", "deny"}}
	seen := map[string]bool{}
	for _, p := range append([]string{worktree}, readOnly...) {
		for _, q := range openCodePathForms(p) {
			if !seen[q] {
				seen[q] = true
				r = append(r, kv{q, "allow"}, kv{filepath.Join(q, "*"), "allow"})
			}
		}
	}
	return r
}

// openCodePathForms is a path as given and, when different, its symlink-resolved form.
func openCodePathForms(p string) []string {
	out := []string{filepath.Clean(p)}
	if real, err := filepath.EvalSymlinks(p); err == nil && real != out[0] {
		out = append(out, real)
	}
	return out
}

// openCodeEditRule allows editing anywhere except the read-only external paths: those
// are denied after the allow, last match wins.
func openCodeEditRule(readOnly []string) any {
	if len(readOnly) == 0 {
		return "allow"
	}
	r := obj{{"*", "allow"}}
	seen := map[string]bool{}
	for _, p := range readOnly {
		for _, q := range openCodePathForms(p) {
			if !seen[q] {
				seen[q] = true
				r = append(r, kv{q, "deny"}, kv{filepath.Join(q, "*"), "deny"})
			}
		}
	}
	return r
}

// openCodeSensitive says a path is somewhere a brief should never open for reading: system
// configuration, a home directory itself or a directory holding one, or a hidden directory in a home directory (keys, tokens, Shepherd's own state).
func openCodeSensitive(p string) bool {
	for _, q := range openCodePathForms(p) {
		for _, root := range []string{"/etc", "/private/etc", "/root", "/var/root", "/proc", "/sys"} {
			if q == root || strings.HasPrefix(q, root+"/") {
				return true
			}
		}
		// A home directory, or a directory holding one, would grant its hidden entries too.
		if h, err := os.UserHomeDir(); err == nil && h != "" {
			for _, hf := range openCodePathForms(h) {
				if hf == q || strings.HasPrefix(hf, q+"/") {
					return true
				}
			}
		}
		if h, err := os.UserHomeDir(); err == nil && h != "" {
			if rel, err := filepath.Rel(h, q); err == nil && !strings.HasPrefix(rel, "..") &&
				rel != "." && strings.HasPrefix(rel, ".") {
				return true
			}
		}
		// Any other user's home: /home/<user>/.x and /Users/<user>/.x.
		parts := strings.Split(q, "/")
		if len(parts) >= 2 && (parts[1] == "home" || parts[1] == "Users") &&
			(len(parts) <= 3 || strings.HasPrefix(parts[3], ".")) {
			return true
		}
	}
	return false
}

var openCodeAbsPath = regexp.MustCompile("(?:^|[\\s\"'`(\\[<])(/[^\\s\"'`)\\]>,;:*?]+)")

// openCodeReadPaths are the absolute paths the texts (the run's brief and the repo's
// brief, never text another agent wrote) name that exist outside the worktree: the run may read them and never write them.
// A path needs two segments, so "/" and "/etc" are not enough, and one that contains the
// worktree is skipped, since denying edits there would deny the worktree's own files.
func openCodeReadPaths(worktree string, texts ...string) []string {
	var out []string
	seen := map[string]bool{}
	for _, t := range texts {
		for _, m := range openCodeAbsPath.FindAllStringSubmatch(t, -1) {
			p := strings.TrimRight(m[1], ".")
			p = filepath.Clean(p)
			if seen[p] || strings.Count(p, "/") < 2 {
				continue
			}
			seen[p] = true
			if _, err := os.Stat(p); err != nil {
				continue
			}
			if openCodeSensitive(p) {
				continue
			}
			if worktree != "" {
				inside := func(a, b string) bool { return a == b || strings.HasPrefix(a, b+"/") }
				skip := false
				// Every form counts: a symlink into the worktree must not put a deny on its files.
				for _, q := range openCodePathForms(p) {
					for _, w := range openCodePathForms(worktree) {
						skip = skip || inside(q, w) || inside(w, q)
					}
				}
				if skip {
					continue
				}
			}
			out = append(out, p)
		}
	}
	return out
}

var openCodeGlabReadOnly = []string{"glab ci list*", "glab ci view*", "glab ci status*", "glab ci trace*",
	"glab api projects/*/pipelines*", "glab api projects/*/jobs*"}

// The flag denies do not assume a space before the flag, since the shell splits on a tab
// too; they over-deny a path that merely contains one of these strings, which is the safe
// side. --hostname and -H/--header are refused so a call stays on the repo's own forge.
var openCodeGlabDeny = []string{"glab api*-X*", "glab api*--method*", "glab api*-f*", "glab api*-F*",
	"glab api*--field*", "glab api*--raw-field*", "glab api*--input*",
	"glab api*-h*", "glab api*--hostname*", "glab api*-H*", "glab api*--header*",
	"glab api*/retry*", "glab api*/cancel*", "glab api*/erase*", "glab api*/play*",
	"glab api*/variables*", "glab api*/artifacts*",
	// Dot segments and percent-encoding could walk out of the allowed endpoints.
	"glab api*..*", "glab api*%*"}

// gateParts splits a gate command where OpenCode splits a shell command before judging
// it: at `&&`, `||` and `;` outside quotes. Each part is trimmed; empty parts are dropped.
func gateParts(gate string) []string {
	var parts []string
	var cur strings.Builder
	var quote rune
	cut := func() {
		if p := strings.TrimSpace(cur.String()); p != "" {
			parts = append(parts, p)
		}
		cur.Reset()
	}
	rs := []rune(gate)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case quote != 0:
			if c == '\\' && quote == '"' && i+1 < len(rs) {
				cur.WriteRune(c)
				i++
				c = rs[i]
			} else if c == quote {
				quote = 0
			}
		case c == '\\' && i+1 < len(rs):
			cur.WriteRune(c)
			i++
			c = rs[i]
		case c == '\'' || c == '"':
			quote = c
		case c == ';':
			cut()
			continue
		case (c == '&' || c == '|') && i+1 < len(rs) && rs[i+1] == c:
			cut()
			i++
			continue
		}
		cur.WriteRune(c)
	}
	cut()
	return parts
}

// openCodeConfig is the run's opencode.json. The permissions are the evaluated set for
// mechanical edits: files may be edited, shell commands are denied except the repo's
// build and test tools (npm included), reading git state and committing, and everything that reaches
// beyond the worktree is denied. Pushing is denied unless the repo lets agents push.
func openCodeConfig(o Opts, s config.OpenCode) string {
	bash := obj{{"*", "deny"}}
	allow := []string{"go test*", "go build*", "go vet*", "gofmt*", "git diff*", "git status*",
		"git log*", "git show*", "git add*", "git commit*", "ls*", "cat *", "git fetch*", "git rebase origin/*", "git merge-base*", "git rev-parse*", "npm *"}
	// The gate is allowed as written, with no trailing wildcard: it is the whole command, and
	// a prefix rule would also allow `make check build` or `make checkfoo`. OpenCode splits a
	// shell command on `&&`, `||` and `;` and judges each part, so a chained gate also allows
	// each of its parts, each as written and exact.
	if g := strings.TrimSpace(o.Gate); g != "" {
		allow = append(allow, g)
		if parts := gateParts(g); len(parts) > 1 {
			allow = append(allow, parts...)
		}
	}
	// The repo's own additions (agent.opencode.allow) sit with the built-in allows, before
	// the glab denies below, so a deny still wins over them.
	allow = append(allow, o.OpenCodeAllow...)
	for _, p := range allow {
		bash = append(bash, kv{p, "allow"})
	}
	// Whatever a repo's list allows, a run never approves, notes on or resolves, and merges
	// only where Opts.Merge says. The wildcard before mr covers `glab -R x mr approve`.
	for _, v := range []string{"approve", "merge", "note", "resolve"} {
		bash = append(bash, kv{"glab*mr " + v + "*", "deny"})
	}
	if o.Merge {
		bash = append(bash, kv{"glab mr view*", "allow"}, kv{"glab mr merge*", "allow"})
	}
	// Read-only glab access to pipelines and jobs, so a run can see why a pipeline failed.
	// Rules are last match wins, so these denies follow every glab allow above: a glab api
	// call is a GET unless it names another method or sends fields or a body.
	for _, p := range openCodeGlabReadOnly {
		bash = append(bash, kv{p, "allow"})
	}
	for _, p := range openCodeGlabDeny {
		bash = append(bash, kv{p, "deny"})
	}
	// Push-agent lanes may lint CI and reply on their own merge request's threads; these
	// follow the denies above so they win, and carry their own denies (perm.go).
	for _, r := range openCodeForgeAllow(o, openCodeWorktreeForms(o)) {
		bash = append(bash, r)
	}
	// A push-agent lane may open its merge request. Only `glab mr create`: merge is
	// Opts.Merge's, and approve and note stay denied by the default.
	if o.Push {
		bash = append(bash, kv{"glab mr create*", "allow"})
	}
	// Explicitly deny interactive rebases to prevent hangs
	bash = append(bash, kv{"git rebase -i*", "deny"})
	bash = append(bash, kv{"git rebase --interactive*", "deny"})
	if o.Push {
		bash = append(bash, kv{"git push*", "allow"})
	} else {
		bash = append(bash, kv{"git push*", "deny"})
	}
	perm := obj{
		{"bash", bash},
		{"edit", openCodeEditRule(o.ReadPaths)},
		{"question", "deny"},
		{"webfetch", "deny"},
		{"websearch", "deny"},
		{"external_directory", openCodeExternal(o.Worktree, o.ReadPaths)},
		{"doom_loop", "deny"},
	}
	cfg := obj{
		// A run never upgrades or shares itself.
		{"autoupdate", false},
		{"share", "disabled"},
		{"permission", perm},
	}
	// Shepherd defines the local provider only for a model meant for it: a bare name, or
	// one under "local/". Any other provider/model (openrouter/vendor/model, say) is left
	// to OpenCode, which uses its own provider of that name and its own login.
	if model, ok := openCodeLocalModel(o.Model); ok && s.Endpoint != "" {
		provider := openCodeLocal
		// false is OpenCode's no-limit value. Zero is not: it aborts at once.
		timeout := any(s.Request().Milliseconds())
		if s.Request() == 0 {
			timeout = false
		}
		prov := obj{
			{"npm", "@ai-sdk/openai-compatible"},
			{"name", provider},
			{"options", obj{
				{"baseURL", s.Endpoint},
				// A model host that stops answering ends the request instead of
				// leaving the run waiting. chunkTimeout is the gap between
				// streamed chunks; OpenCode accepts only a positive number.
				{"timeout", timeout},
				{"chunkTimeout", s.Chunk().Milliseconds()},
			}},
		}
		if model != "" {
			ctx, out := s.Limits()
			prov = append(prov, kv{"models", obj{{model, obj{
				{"name", model},
				{"limit", obj{{"context", ctx}, {"output", out}}},
			}}}})
		}
		cfg = append(cfg, kv{"provider", obj{{provider, prov}}})
	}
	if o.Worker != "" {
		cfg = append(cfg, kv{"mcp", obj{{"shepherd", obj{
			{"type", "local"},
			{"command", []string{o.Worker, "mcp", "--worker"}},
			{"enabled", true},
		}}}})
		perm = append(perm, kv{"shepherd_*", "allow"})
		cfg[2].v = perm
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// openCodeEvent is one line of `opencode run --format json`.
type openCodeEvent struct {
	Type      string `json:"type"`
	SessionID string `json:"sessionID"`
	Error     struct {
		Name string `json:"name"`
		Data struct {
			Message string `json:"message"`
		} `json:"data"`
	} `json:"error"`
	Part struct {
		Type   string  `json:"type"`
		Text   string  `json:"text"`
		Tool   string  `json:"tool"`
		Reason string  `json:"reason"`
		Cost   float64 `json:"cost"`
		Tokens struct {
			Input  int `json:"input"`
			Output int `json:"output"`
		} `json:"tokens"`
		State struct {
			Status string          `json:"status"`
			Input  json.RawMessage `json:"input"`
			Error  string          `json:"error"`
		} `json:"state"`
	} `json:"part"`
}

// openCodeRun is what is known of a session's current run while its events stream.
type openCodeRun struct {
	changed bool // a completed edit, write or commit
	printed bool // the model wrote a tool call as text
	in, out int
	cost    float64 // summed over the run's steps
}

var (
	runsMu   sync.Mutex
	openRuns = map[string]*openCodeRun{} // by session id
)

// editTools are OpenCode's tools that change files.
var editTools = map[string]bool{"edit": true, "write": true, "patch": true, "multiedit": true, "apply_patch": true}

// printedToolCall matches the markup a model writes when it prints a tool call as text
// instead of making it.
var printedToolCall = regexp.MustCompile(`<tool_call>|<function=|"name"\s*:\s*"(edit|write|bash|read)"\s*,\s*"arguments"`)

// openCodeOutput reads a line for a run whose model is not known: the local case.
func openCodeOutput(line string) Output { return openCodeReader("", nil)(line) }

// openCodeHosted says a run's model is served by a hosted provider (openrouter/...,
// say) rather than the local endpoint.
func openCodeHosted(model string) bool {
	_, local := openCodeLocalModel(model)
	return !local
}

// openCodeToolsNote is the guidance every OpenCode run gets, on a local model or a
// hosted one: how to call Shepherd's tools and how to commit, including committing
// as it goes, because a run that runs out of context loses uncommitted work.
const openCodeToolsNote = "Make one tool call at a time through the tool interface, never write a tool call out as text. " +
	"Shepherd's tools are named shepherd_ask_human, shepherd_ask_shepherd, shepherd_report and shepherd_gate. " +
	"Commit with `git add` then `git commit`. On a large task, commit as you go in small commits: a run that runs out of context loses uncommitted work. " +
	"Before you push, call shepherd_gate after your last commit: your shell may not run `shepherd`, and a push is refused without a passing gate for that commit. " +
	"If your shell refuses the gate's command, do not stop: call shepherd_gate, which runs the gate for you and reports its output."

// openCodeLocalNote is the small-model limits: a local model keeps to small
// mechanical edits and does not write tests.
const openCodeLocalNote = "You run on a small local model, so keep to small mechanical edits. " +
	openCodeToolsNote +
	" Do not write tests in a typed codebase: stop and say so instead."

// openCodeHostedNote is the standard rules: a hosted model does real work, tests
// included, as for any agent.
const openCodeHostedNote = "You run on a hosted model: do the work as for any agent, tests included. " +
	openCodeToolsNote

// openCodeNote is the brief's adapter note for a run on model: the tool-calling
// guidance and the commit-as-you-go rule for every run, with the small-model limits
// for a local model and the standard rules for a hosted one. An empty model keeps
// the local note, as before.
func openCodeNote(model string) string {
	if openCodeHosted(model) {
		return openCodeHostedNote
	}
	return openCodeLocalNote
}

// openCodeReader is the adapter's Read for a run on model.
func openCodeReader(model string, h *OpenCodeHost) func(string) Output {
	hosted := openCodeHosted(model)
	return func(line string) Output { return openCodeRead(line, hosted, h) }
}

// openCodeRead turns one line of the run's output into the run log's line and cost.
// Cost is 0 on a local model: OpenCode prices a model it has no rates for at 0, and
// the runner records that rather than inventing one. A hosted provider's per-step cost
// is OpenCode's own estimate from its price table, not the provider's invoice (its
// events carry no billed cost or generation id): it is passed on, summed per run and
// labelled as an estimate. A final step with no edit or commit in the run is called out
// in the log, since the process exits 0 either way.
func openCodeRead(line string, hosted bool, h *OpenCodeHost) Output {
	var e openCodeEvent
	if json.Unmarshal([]byte(line), &e) != nil || e.Type == "" {
		return Output{Show: line}
	}
	switch e.Type {
	case "text":
		run := openRunFor(e.SessionID)
		if printedToolCall.MatchString(e.Part.Text) {
			run.printed = true
		}
		return Output{Show: strings.TrimSpace(e.Part.Text)}
	case "tool_use":
		run := openRunFor(e.SessionID)
		st := e.Part.State
		if st.Status == "completed" && openCodeChanged(e.Part.Tool, st.Input) {
			run.changed = true
		}
		in := clip(string(st.Input), 160)
		if st.Status == "error" {
			return Output{Show: fmt.Sprintf("→ %s %s: %s", e.Part.Tool, in, clip(st.Error, 200))}
		}
		return Output{Show: fmt.Sprintf("→ %s %s", e.Part.Tool, in)}
	case "step_finish":
		run := openRunFor(e.SessionID)
		run.in += e.Part.Tokens.Input
		run.out += e.Part.Tokens.Output
		run.cost += e.Part.Cost
		o := Output{USD: e.Part.Cost}
		if e.Part.Reason == "tool-calls" {
			return o
		}
		o.Show = openCodeEnd(e.SessionID, run, e.Part.Reason, hosted, h)
		return o
	case "error":
		msg := e.Error.Data.Message
		if msg == "" {
			msg = e.Error.Name
		}
		return Output{Show: "ERROR " + e.Error.Name + ": " + clip(msg, 300)}
	}
	return Output{}
}

// openCodeEnd closes a session's run in the log and forgets its state.
func openCodeEnd(session string, run *openCodeRun, reason string, hosted bool, h *OpenCodeHost) string {
	runsMu.Lock()
	delete(openRuns, session)
	runsMu.Unlock()
	ver := ""
	if bin := openCodeBin(h.settings()); bin != "" {
		if v, err := h.version(bin); err == nil {
			ver = ", opencode " + v
		}
	}
	billed := "no billed cost (a local model has no rates)"
	switch {
	case hosted && run.cost > 0:
		billed = fmt.Sprintf("cost $%.4f (estimate from OpenCode's price table, not the provider's invoice: it can be several times low when cache reads are billed at the full input rate)", run.cost)
	case hosted:
		billed = "cost unknown (hosted model: OpenCode reported none, and its events carry no provider cost)"
	case run.cost > 0:
		billed = fmt.Sprintf("cost $%.4f", run.cost)
	}
	s := fmt.Sprintf("# opencode ended (%s): %d tokens in, %d out, %s%s", reason, run.in, run.out, billed, ver)
	switch {
	case run.printed && !run.changed:
		s += "\n# shepherd: WARNING the model printed a tool call as text and changed nothing; exit 0 here is not a success"
	case !run.changed:
		s += "\n# shepherd: WARNING opencode ended its turn without editing a file or committing; exit 0 here is not a success"
	}
	return s
}

func openRunFor(session string) *openCodeRun {
	runsMu.Lock()
	defer runsMu.Unlock()
	r := openRuns[session]
	if r == nil {
		r = &openCodeRun{}
		openRuns[session] = r
	}
	return r
}

// openCodeChanged says a completed tool call changed the lane: a file tool, a commit,
// or gofmt -w.
func openCodeChanged(tool string, input json.RawMessage) bool {
	if editTools[tool] {
		return true
	}
	if tool != "bash" {
		return false
	}
	var in struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(input, &in) != nil {
		return false
	}
	c := in.Command
	return strings.Contains(c, "git commit") || (strings.Contains(c, "gofmt") && strings.Contains(c, " -w"))
}

// openCodeSession reads the session id every JSON event carries.
func openCodeSession(line string) string {
	if !strings.HasPrefix(line, "{") {
		return ""
	}
	var e struct {
		SessionID string `json:"sessionID"`
	}
	if json.Unmarshal([]byte(line), &e) != nil {
		return ""
	}
	return e.SessionID
}

// openCodeWorktreeForms are the forms of the run's worktree path, none when it has none.
func openCodeWorktreeForms(o Opts) []string {
	if o.Worktree == "" {
		return nil
	}
	return openCodePathForms(o.Worktree)
}
