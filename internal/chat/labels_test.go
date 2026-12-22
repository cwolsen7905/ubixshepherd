package chat

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/desk"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// toolDesk calls the tools it is given, then replies.
type toolDesk struct{ calls []desk.ToolCall }

func (d toolDesk) Turn(_ context.Context, session, _ string, emit func(Line)) (string, error) {
	for _, c := range d.calls {
		emit(Line{Kind: KindTool, Text: c.Name})
		b, _ := json.Marshal(c)
		emit(Line{Kind: KindToolCall, Text: string(b)})
	}
	emit(Line{Kind: KindDesk, Text: "Nothing needs you."})
	return "s", nil
}

// A reply is followed by a line naming what its turn touched, looked up through the
// daemon; a turn that touched no repo gets none, and the calls are never shown.
func TestReplyIsLabelledWithWhatItTouched(t *testing.T) {
	m, _, a := newTestModel()
	a.lanes = []api.LaneView{{Lane: store.Lane{ID: 4, Name: "feat/login"}, Repo: "app"}}
	a.groups = []api.GroupSummary{{Name: "shop", Repos: []string{"app"}}}
	m.desk = toolDesk{calls: []desk.ToolCall{{Name: "lane_run", Input: map[string]any{"repo": "app", "lane": "feat/login"}}}}
	typeLine(t, m, "how is login?")
	if has(m.Lines(), KindToolCall, "") {
		t.Errorf("a tool call was shown: %+v", m.Lines())
	}
	if !has(m.Lines(), KindLabels, "⌗ group shop · repo app · lane feat/login") {
		t.Errorf("labels: %+v", m.Lines())
	}
	if got := ansi.Strip(renderLine(Line{Kind: KindLabels, Text: "⌗ group shop"}, 80)); got != "  ⌗ group shop" {
		t.Errorf("rendered: %q", got)
	}

	m2, _, _ := newTestModel()
	m2.desk = toolDesk{calls: []desk.ToolCall{{Name: "shepherd_status"}}}
	typeLine(t, m2, "status?")
	if has(m2.Lines(), KindLabels, "") {
		t.Errorf("labels for a turn that touched no repo: %+v", m2.Lines())
	}
}

func TestLabelsTextFoldsManyGroups(t *testing.T) {
	l := &store.TurnLabels{Groups: []string{"a", "b", "c"}, Repos: []store.LabelRepo{{Name: "gitlab.example.com/acme/game", Worker: "laptop"}}, Workers: []string{"laptop"}}
	if got := labelsText(l); got != "⌗ 3 groups · repo game · on laptop" {
		t.Errorf("text: %q", got)
	}
	if labelsText(nil) != "" {
		t.Error("nil labels have text")
	}
}

// questionModel has one desk question the daemon's desk asked (turn 5) and one this
// chat's desk asked (turn 0), both with options.
func questionModel() (*Model, *fakeDesk, *fakeAPI) {
	m, d, a := newTestModel()
	now := time.Date(2026, time.December, 21, 12, 0, 0, 0, time.UTC)
	m.clock = func() time.Time { return now }
	a.questions = []store.Question{
		{ID: 12, Turn: 5, Text: "Close lane 841?", Options: []string{"close it", "keep it"}, Recommendation: "close it", State: store.QuestionOpen, Created: now.Add(-time.Minute)},
		{ID: 13, Text: "Which branch?", Options: []string{"main", "dev"}, State: store.QuestionOpen, Created: now},
	}
	m.questions = append([]store.Question(nil), a.questions...)
	return m, d, a
}

// A desk question waits in the dock with its options and is answered as a decision is:
// Tab to it, a number picks. The daemon desk's question goes back to that desk as a
// reply; this chat's goes to this desk, quoted, and is marked answered with the words.
func TestDockAnswersDeskQuestions(t *testing.T) {
	m, d, a := questionModel()
	press(t, m, keyTab)
	if m.focusDecision != -12 {
		t.Fatalf("focus %d", m.focusDecision)
	}
	view := ansi.Strip(m.View())
	for _, want := range []string{"? question Q12 · the front desk asked", "1. close it", "2. keep it", "recommends: close it"} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}
	press(t, m, key("2"))
	if len(a.replies) != 1 || a.replies[0] != "12: keep it" {
		t.Errorf("replies: %v", a.replies)
	}
	if !has(m.Lines(), KindYou, "answer to question Q12: keep it") {
		t.Errorf("lines: %+v", m.Lines())
	}

	// The chat desk's own question: no recommendation, so a pick waits for Enter.
	press(t, m, keyTab)
	if m.focusDecision != -13 {
		t.Fatalf("focus %d", m.focusDecision)
	}
	press(t, m, key("2"))
	press(t, m, keyEnter)
	if a.qAnswers[13] != "dev" {
		t.Errorf("marked answered: %v", a.qAnswers)
	}
	d.mu.Lock()
	got := strings.Join(d.got, "\n---\n")
	d.mu.Unlock()
	if !strings.Contains(got, "[Replying to your question 13: Which branch?]\n\ndev") {
		t.Errorf("desk got: %s", got)
	}
	if len(m.questions) != 0 {
		t.Errorf("questions left: %+v", m.questions)
	}
}

func TestReplyCommandTakesAnOptionNumber(t *testing.T) {
	m, _, a := questionModel()
	typeLine(t, m, "/reply Q12 1")
	if len(a.replies) != 1 || a.replies[0] != "12: close it" {
		t.Errorf("replies: %v", a.replies)
	}
}

func TestReplyCommandRefusesUnknownQuestion(t *testing.T) {
	m, d, a := questionModel()
	typeLine(t, m, "/reply Q99 nope")
	if len(a.replies) != 0 || len(a.qAnswers) != 0 {
		t.Fatalf("answered unknown question: replies %v, qAnswers %v", a.replies, a.qAnswers)
	}
	d.mu.Lock()
	gotDesk := len(d.got)
	d.mu.Unlock()
	if gotDesk != 0 {
		t.Fatal("unknown question went through the desk")
	}
	if !has(m.Lines(), KindError, "no open question 99") {
		t.Errorf("lines: %+v", m.Lines())
	}
	if len(m.questions) != 2 {
		t.Errorf("questions changed: %+v", m.questions)
	}
}

// An answer that cannot be delivered, or recorded, puts the question back in the dock
// to try again; the chat desk still gets the person's words when only the marking fails.
func TestQuestionReturnsToTheDockWhenTheAnswerFails(t *testing.T) {
	m, _, a := questionModel()
	a.replyErr = errors.New("daemon away")
	typeLine(t, m, "/reply 12 keep it")
	if !slices.ContainsFunc(m.questions, func(q store.Question) bool { return q.ID == 12 }) {
		t.Errorf("Q12 left the dock: %+v", m.questions)
	}
	if !has(m.Lines(), KindError, "Not sent: daemon away. Question Q12 is back in the dock.") {
		t.Errorf("lines: %+v", m.Lines())
	}

	m2, d, a2 := questionModel()
	a2.qAnswerErr = errors.New("refused")
	typeLine(t, m2, "/reply 13 dev")
	d.mu.Lock()
	got := strings.Join(d.got, "\n")
	d.mu.Unlock()
	if !strings.Contains(got, "[Replying to your question 13: Which branch?]\n\ndev") {
		t.Errorf("the desk did not get the words: %s", got)
	}
	if !slices.ContainsFunc(m2.questions, func(q store.Question) bool { return q.ID == 13 }) || !has(m2.Lines(), KindError, "could not be marked answered") {
		t.Errorf("questions %+v lines %+v", m2.questions, m2.Lines())
	}
}
