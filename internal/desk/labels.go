package desk

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/ubixsys/ubixshepherd/internal/store"
)

// A desk reply is labelled with what its turn touched: the groups, repos, lanes and
// workers of the tools the desk called. Shepherd derives them from the calls themselves,
// after the turn, so they cost the model nothing and are never its guess.

// ToolCall is one tool the desk called in a turn: its name without the MCP server's
// prefix, and its arguments.
type ToolCall struct {
	Name  string         `json:"name"`
	Input map[string]any `json:"input,omitempty"`
}

// KindToolCall is a Line carrying a ToolCall as JSON. It is for the labels and is never
// stored or shown: the short tool line (store.DeskTool) is.
const KindToolCall = "tool_call"

// NewToolCall is the call of a tool_use block: its name, with Claude Code's mcp__<server>__
// prefix taken off, and its input.
func NewToolCall(name string, input json.RawMessage) ToolCall {
	if rest, ok := strings.CutPrefix(name, "mcp__"); ok {
		if _, tool, ok := strings.Cut(rest, "__"); ok {
			name = tool
		}
	}
	c := ToolCall{Name: name}
	_ = json.Unmarshal(input, &c.Input)
	return c
}

// ToolCallLine is the call as a KindToolCall line.
func ToolCallLine(c ToolCall) Line {
	b, _ := json.Marshal(c)
	return Line{Kind: KindToolCall, Text: string(b)}
}

// ParseToolCall reads a KindToolCall line's text.
func ParseToolCall(text string) (ToolCall, bool) {
	var c ToolCall
	return c, json.Unmarshal([]byte(text), &c) == nil && c.Name != ""
}

// laneNameTools are the tools whose name argument is a lane's; others take lane.
var laneNameTools = map[string]bool{
	"lane_open": true, "lane_widen": true, "lane_narrow": true, "lane_close": true, "lane_ship": true, "lane_diff": true,
}

// runIDTools are the tools whose id argument is a run's.
var runIDTools = map[string]bool{
	"run_continue": true, "run_status": true, "run_stop": true, "run_dismiss": true, "run_undismiss": true, "run_why": true, "run_fix": true,
}

// Touched is what a turn's calls name before anything is looked up.
type Touched struct {
	Repos     []string
	Lanes     []store.LabelLane // by repo and name, or by id
	Runs      []int64
	Decisions []int64
	Groups    []string
	Workers   []string
}

// Touch reads what each call names: a repo, a lane (by name with its repo, or by id), a
// run, a decision, a group and a worker. Calls that name nothing in the workspace (the
// status, the feed, topics) add nothing.
func Touch(calls []ToolCall) Touched {
	var t Touched
	for _, c := range calls {
		a := c.Input
		repo, worker := argStr(a, "repo"), argStr(a, "worker")
		if repo != "" {
			t.Repos = append(t.Repos, repo)
		}
		if worker != "" {
			t.Workers = append(t.Workers, worker)
		}
		if g := argStr(a, "group"); g != "" {
			t.Groups = append(t.Groups, g)
		}
		lane := argStr(a, "lane")
		if laneNameTools[c.Name] {
			lane = argStr(a, "name")
		}
		if lane != "" {
			t.Lanes = append(t.Lanes, store.LabelLane{Name: lane, Repo: repo, Worker: worker})
		} else if id := argInt(a, "lane"); id > 0 {
			t.Lanes = append(t.Lanes, store.LabelLane{ID: id, Worker: worker})
		}
		// A run, decision or request id on a controller is a worker's own: it is looked
		// up only here, where it is this daemon's.
		if worker == "" {
			if runIDTools[c.Name] {
				if id := argInt(a, "id"); id > 0 {
					t.Runs = append(t.Runs, id)
				}
			}
			if c.Name == "decision_answer" {
				if id := argInt(a, "id"); id > 0 {
					t.Decisions = append(t.Decisions, id)
				}
			}
		}
	}
	return t
}

func argStr(a map[string]any, k string) string {
	s, _ := a[k].(string)
	return strings.TrimSpace(s)
}

func argInt(a map[string]any, k string) int64 {
	switch v := a[k].(type) {
	case float64:
		return int64(v)
	case string:
		var n int64
		for _, r := range v {
			if r < '0' || r > '9' {
				return 0
			}
			n = n*10 + int64(r-'0')
		}
		return n
	}
	return 0
}

// LabelLookup is what labelling needs to know of the workspace. Each may fail; what it
// cannot say is left out.
type LabelLookup struct {
	// Lanes are the workspace's lanes, closed ones too (a turn may have closed one), and
	// on a controller its workers' lanes with their worker and repo origin.
	Lanes func(ctx context.Context) ([]store.LabelLane, error)
	// RunLane is the lane of a run, closed or not; DecisionRun the run of a decision.
	RunLane     func(ctx context.Context, run int64) (store.LabelLane, error)
	DecisionRun func(ctx context.Context, decision int64) (int64, error)
	// Groups maps a repo's name (or origin) to its group.
	Groups func(ctx context.Context) (map[string]string, error)
}

// Labels are the turn's labels: the lanes its calls named, found among the lanes; the
// repos it named and those lanes' repos; the groups of those repos and any group it
// named; and the workers it named or its lanes live on. A call that names a repo only
// (a file read) labels the repo, not a lane. Nil when the turn touched no repo, lane or
// group.
func (l LabelLookup) Labels(ctx context.Context, calls []ToolCall) *store.TurnLabels {
	t := Touch(calls)
	if len(t.Repos)+len(t.Lanes)+len(t.Runs)+len(t.Decisions)+len(t.Groups) == 0 {
		return nil
	}
	var lanes []store.LabelLane
	if l.Lanes != nil {
		lanes, _ = l.Lanes(ctx)
	}
	out := &store.TurnLabels{}
	repoWorker := map[string]string{}
	addRepo := func(name, worker string) {
		if name == "" {
			return
		}
		if w, ok := repoWorker[name]; !ok || (w == "" && worker != "") {
			repoWorker[name] = worker
		}
	}
	addLane := func(ln store.LabelLane) {
		if !slices.ContainsFunc(out.Lanes, func(x store.LabelLane) bool { return x.ID == ln.ID && x.Name == ln.Name && x.Worker == ln.Worker }) {
			out.Lanes = append(out.Lanes, ln)
		}
		addRepo(ln.Repo, ln.Worker)
	}
	byID := func(id int64, worker string) (store.LabelLane, bool) {
		for _, ln := range lanes {
			if ln.ID == id && ln.Worker == worker {
				return ln, true
			}
		}
		return store.LabelLane{}, false
	}
	for _, want := range t.Lanes {
		if want.Name == "" {
			if ln, ok := byID(want.ID, want.Worker); ok {
				addLane(ln)
			}
			continue
		}
		// A lane is found by its name and the repo the call named. A call that named no
		// repo takes the lane only when one lane has that name: names such as fix/docs
		// repeat across repos, and a guess would label another repo's lane.
		var match []store.LabelLane
		for _, ln := range lanes {
			if ln.Name == want.Name && (want.Repo == "" || sameRepo(ln.Repo, want.Repo)) && (want.Worker == "" || ln.Worker == want.Worker) {
				match = append(match, ln)
			}
		}
		switch {
		case len(match) == 1:
			addLane(match[0])
		case len(match) == 0 && want.Repo != "":
			// A lane opened through a worker the controller has not heard of yet, or one
			// the call named wrongly: shown by its name, without a link.
			addLane(store.LabelLane{Name: want.Name, Repo: want.Repo, Worker: want.Worker})
		}
	}
	runs := t.Runs
	if l.DecisionRun != nil {
		for _, d := range t.Decisions {
			if r, err := l.DecisionRun(ctx, d); err == nil && r > 0 {
				runs = append(runs, r)
			}
		}
	}
	if l.RunLane != nil {
		for _, r := range runs {
			if ln, err := l.RunLane(ctx, r); err == nil && ln.Name != "" {
				addLane(ln)
			}
		}
	}
	for _, r := range t.Repos {
		w := ""
		for _, ln := range out.Lanes {
			if sameRepo(ln.Repo, r) && ln.Worker != "" {
				w = ln.Worker
			}
		}
		if w == "" && len(t.Workers) == 1 {
			w = t.Workers[0]
		}
		addRepo(r, w)
	}
	for name, w := range repoWorker {
		out.Repos = append(out.Repos, store.LabelRepo{Name: name, Worker: w})
	}
	slices.SortFunc(out.Repos, func(a, b store.LabelRepo) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(out.Lanes, func(a, b store.LabelLane) int {
		if c := strings.Compare(a.Repo, b.Repo); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	groups := append([]string(nil), t.Groups...)
	if l.Groups != nil && len(out.Repos) > 0 {
		if of, err := l.Groups(ctx); err == nil {
			for _, r := range out.Repos {
				if g := groupOf(of, r.Name); g != "" {
					groups = append(groups, g)
				}
			}
		}
	}
	out.Groups = sortedSet(groups)
	workers := append([]string(nil), t.Workers...)
	for _, r := range out.Repos {
		workers = append(workers, r.Worker)
	}
	out.Workers = sortedSet(workers)
	if out.Empty() {
		return nil
	}
	return out
}

// sameRepo says whether two names give one repo: equal, or one the origin whose last
// part the other is (gitlab.example.com/group/app and app). An empty name matches any.
func sameRepo(a, b string) bool {
	if a == "" || b == "" || a == b {
		return true
	}
	return repoBase(a) == repoBase(b)
}

// repoBase is a repo name or origin's last path part, without .git.
func repoBase(s string) string {
	s = strings.TrimSuffix(strings.TrimSuffix(s, "/"), ".git")
	if i := strings.LastIndexAny(s, "/:"); i >= 0 {
		s = s[i+1:]
	}
	return s
}

// groupOf is the group of a repo by its name, or by its origin's last part.
func groupOf(of map[string]string, repo string) string {
	if g := of[repo]; g != "" {
		return g
	}
	base := repoBase(repo)
	for r, g := range of {
		if repoBase(r) == base {
			return g
		}
	}
	return ""
}

func sortedSet(in []string) []string {
	var out []string
	for _, s := range in {
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out
}
