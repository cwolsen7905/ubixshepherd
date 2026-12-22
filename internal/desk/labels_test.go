package desk

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

func call(name string, input map[string]any) ToolCall { return ToolCall{Name: name, Input: input} }

func TestNewToolCallTakesOffTheServerPrefix(t *testing.T) {
	c := NewToolCall("mcp__shepherd__lane_run", json.RawMessage(`{"repo":"app","lane":"feat/x"}`))
	if c.Name != "lane_run" || c.Input["lane"] != "feat/x" {
		t.Errorf("call: %+v", c)
	}
	back, ok := ParseToolCall(ToolCallLine(c).Text)
	if !ok || !reflect.DeepEqual(back, c) {
		t.Errorf("round trip: %+v %v", back, ok)
	}
	if c := NewToolCall("Read", json.RawMessage(`{"file_path":"x"}`)); c.Name != "Read" {
		t.Errorf("plain tool: %+v", c)
	}
}

func lookup() LabelLookup {
	return LabelLookup{
		Lanes: func(context.Context) ([]store.LabelLane, error) {
			return []store.LabelLane{
				{ID: 4, Name: "feat/login", Repo: "app"},
				{ID: 5, Name: "fix/docs", Repo: "docs"},
				{ID: 6, Name: "fix/docs", Repo: "app"},
				{ID: 9, Name: "feat/ui", Repo: "gitlab.example.com/acme/game", Worker: "laptop"},
			}, nil
		},
		RunLane: func(_ context.Context, run int64) (store.LabelLane, error) {
			if run == 17 {
				return store.LabelLane{ID: 3, Name: "chore/old", Repo: "app"}, nil
			}
			return store.LabelLane{}, errors.New("no run")
		},
		DecisionRun: func(_ context.Context, id int64) (int64, error) { return 17, nil },
		Groups: func(context.Context) (map[string]string, error) {
			return map[string]string{"app": "shop", "docs": "site", "game": "play"}, nil
		},
	}
}

func TestLabelsFromTheToolsCalled(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name  string
		calls []ToolCall
		want  *store.TurnLabels
	}{
		{"nothing touched", []ToolCall{call("shepherd_status", nil), call("feed_recent", map[string]any{"limit": 5.0})}, nil},
		{"a lane run", []ToolCall{call("lane_run", map[string]any{"repo": "app", "lane": "feat/login", "task": "x"})},
			&store.TurnLabels{Groups: []string{"shop"}, Repos: []store.LabelRepo{{Name: "app"}}, Lanes: []store.LabelLane{{ID: 4, Name: "feat/login", Repo: "app"}}}},
		{"a file read labels the repo only", []ToolCall{call("repo_cat", map[string]any{"repo": "docs", "path": "README.md"})},
			&store.TurnLabels{Groups: []string{"site"}, Repos: []store.LabelRepo{{Name: "docs"}}}},
		{"a run and a decision find their lane", []ToolCall{call("run_status", map[string]any{"id": 17.0}), call("decision_answer", map[string]any{"id": 2.0, "answer": "yes"})},
			&store.TurnLabels{Groups: []string{"shop"}, Repos: []store.LabelRepo{{Name: "app"}}, Lanes: []store.LabelLane{{ID: 3, Name: "chore/old", Repo: "app"}}}},
		{"a worker's lane by origin", []ToolCall{call("lane_close", map[string]any{"repo": "gitlab.example.com/acme/game", "name": "feat/ui"})},
			&store.TurnLabels{Groups: []string{"play"}, Repos: []store.LabelRepo{{Name: "gitlab.example.com/acme/game", Worker: "laptop"}},
				Lanes: []store.LabelLane{{ID: 9, Name: "feat/ui", Repo: "gitlab.example.com/acme/game", Worker: "laptop"}}, Workers: []string{"laptop"}}},
		{"a lane not known yet keeps its name", []ToolCall{call("lane_open", map[string]any{"repo": "app", "name": "feat/new"})},
			&store.TurnLabels{Groups: []string{"shop"}, Repos: []store.LabelRepo{{Name: "app"}}, Lanes: []store.LabelLane{{Name: "feat/new", Repo: "app"}}}},
		{"a run id on a worker is not looked up here", []ToolCall{call("run_status", map[string]any{"id": 17.0, "worker": "home"})}, nil},
		{"a lane named without a repo, in two repos, is not guessed", []ToolCall{call("ask_shepherd", map[string]any{"lane": "fix/docs"})}, nil},
		{"a lane named without a repo, in one, is found", []ToolCall{call("ask_shepherd", map[string]any{"lane": "feat/login"})},
			&store.TurnLabels{Groups: []string{"shop"}, Repos: []store.LabelRepo{{Name: "app"}}, Lanes: []store.LabelLane{{ID: 4, Name: "feat/login", Repo: "app"}}}},
		{"the repo picks among lanes of one name", []ToolCall{call("lane_run", map[string]any{"repo": "docs", "lane": "fix/docs"})},
			&store.TurnLabels{Groups: []string{"site"}, Repos: []store.LabelRepo{{Name: "docs"}}, Lanes: []store.LabelLane{{ID: 5, Name: "fix/docs", Repo: "docs"}}}},
		{"two groups", []ToolCall{call("lane_list", map[string]any{"repo": "app"}), call("lane_list", map[string]any{"repo": "docs"}), call("group_brief", map[string]any{"group": "shop"})},
			&store.TurnLabels{Groups: []string{"shop", "site"}, Repos: []store.LabelRepo{{Name: "app"}, {Name: "docs"}}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := lookup().Labels(ctx, c.calls)
			if !reflect.DeepEqual(got, c.want) {
				g, _ := json.Marshal(got)
				w, _ := json.Marshal(c.want)
				t.Errorf("labels\n%s\nwant\n%s", g, w)
			}
		})
	}
}

// labeller is a desk that reads a lane's state and says so: its turn's end carries the
// lane, its repo and group as labels, stored with the turn.
type labeller struct{}

func (labeller) Turn(_ context.Context, s Spec, emit func(Line)) error {
	emit(Line{Kind: store.DeskTool, Text: "lane_list app"})
	emit(ToolCallLine(ToolCall{Name: "lane_list", Input: map[string]any{"repo": "app"}}))
	emit(Line{Kind: store.DeskAssistant, Text: "Nothing needs you.\n\nStatus:\n- app is quiet"})
	return nil
}

func TestTurnEndCarriesItsLabels(t *testing.T) {
	r := newRig(t, func(o *Options) {
		o.Agent = labeller{}
		o.Config = func() config.Config {
			c := config.Default()
			c.Groups = map[string]config.Group{"shop": {Repos: []string{"app"}}}
			return c
		}
	})
	ctx := context.Background()
	if _, err := r.st.SaveWorkspace(ctx, r.ws, []store.Repo{{Name: "app", Path: "/x/app"}}); err != nil {
		t.Fatal(err)
	}
	d := r.desk(t)
	if _, _, err := d.Send(ctx, "how is app?"); err != nil {
		t.Fatal(err)
	}
	es := r.waitEnded(t, 1)
	var end store.DeskEvent
	for _, e := range es {
		if e.Kind == store.DeskTurnEnd {
			end = e
		}
		if e.Kind == KindToolCall {
			t.Errorf("a tool call was stored: %+v", e)
		}
	}
	want := &store.TurnLabels{Groups: []string{"shop"}, Repos: []store.LabelRepo{{Name: "app"}}}
	if !reflect.DeepEqual(end.Labels, want) {
		t.Errorf("turn end labels: %+v", end.Labels)
	}
}
