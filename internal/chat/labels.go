package chat

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ubixsys/ubixshepherd/internal/desk"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// Each desk reply is followed by a line naming what its turn touched, derived from the
// tools the desk called (desk.LabelLookup), as the daemon's desk labels its turns.

// manyGroups is how many groups a label line names before it folds them to a count.
const manyGroups = 3

// labelsMsg is the labels of a finished turn, or nil for none.
type labelsMsg struct{ labels *store.TurnLabels }

// labelTurn looks up what the turn's calls touched, through the daemon.
func (m *Model) labelTurn(calls []desk.ToolCall) tea.Cmd {
	if len(calls) == 0 {
		return nil
	}
	ws := m.workspace.ID
	decisionRuns := make(map[int64]int64, len(m.decisions))
	for _, d := range m.decisions {
		decisionRuns[d.ID] = d.RunID
	}
	lookup := desk.LabelLookup{
		Lanes: func(ctx context.Context) ([]store.LabelLane, error) {
			ls, err := m.api.Lanes(ctx, ws, 0)
			if err != nil {
				return nil, err
			}
			out := make([]store.LabelLane, 0, len(ls))
			for _, l := range ls {
				out = append(out, store.LabelLane{ID: l.ID, Name: l.Name, Repo: l.Repo})
			}
			return out, nil
		},
		RunLane: func(ctx context.Context, id int64) (store.LabelLane, error) {
			r, err := m.api.Run(ctx, id)
			return store.LabelLane{ID: r.LaneID, Name: r.Lane, Repo: r.Repo}, err
		},
		DecisionRun: func(ctx context.Context, id int64) (int64, error) {
			if runID, ok := decisionRuns[id]; ok {
				return runID, nil
			}
			return 0, fmt.Errorf("decision %d is not open", id)
		},
		Groups: func(ctx context.Context) (map[string]string, error) {
			gl, err := m.api.Groups(ctx)
			if err != nil {
				return nil, err
			}
			of := map[string]string{}
			for _, g := range gl.Groups {
				if g.Name == "" {
					continue
				}
				for _, r := range g.Repos {
					of[r] = g.Name
				}
			}
			return of, nil
		},
	}
	ctx := m.ctx
	return func() tea.Msg { return labelsMsg{lookup.Labels(ctx, calls)} }
}

// labelsText is the line of labels: "shop · app · feat/login (app) · on laptop", with
// many groups as a count; "" for none.
func labelsText(l *store.TurnLabels) string {
	if l.Empty() {
		return ""
	}
	var parts []string
	switch n := len(l.Groups); {
	case n >= manyGroups:
		parts = append(parts, fmt.Sprintf("%d groups", n))
	case n > 0:
		parts = append(parts, "group "+strings.Join(l.Groups, ", "))
	}
	if len(l.Repos) > 0 {
		names := make([]string, len(l.Repos))
		for i, r := range l.Repos {
			names[i] = repoShort(r.Name)
		}
		parts = append(parts, "repo "+strings.Join(names, ", "))
	}
	if len(l.Lanes) > 0 {
		names := make([]string, len(l.Lanes))
		for i, ln := range l.Lanes {
			names[i] = ln.Name
		}
		parts = append(parts, "lane "+strings.Join(names, ", "))
	}
	if len(l.Workers) > 0 {
		parts = append(parts, "on "+strings.Join(l.Workers, ", "))
	}
	return "⌗ " + strings.Join(parts, " · ")
}

// repoShort is a repo's name, or the last part of its origin.
func repoShort(s string) string {
	s = strings.TrimSuffix(s, ".git")
	if i := strings.LastIndex(s, "/"); i >= 0 && strings.Contains(s, ".") {
		return s[i+1:]
	}
	return s
}
