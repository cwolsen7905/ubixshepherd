package chat

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// Decisions are answered in place: Tab moves focus from the input to the decisions in
// the dock (Shift-Tab back), a number key picks an option, and Esc returns to the input.
// An answer is always the person's own key press: nothing here answers on a timer, by
// default, or for the desk.

// reDestructive is options that sound like they lose something; picking one asks for
// Enter first.
var reDestructive = regexp.MustCompile(`(?i)\b(delete|remove|drop|destroy|discard|wipe|purge|erase|overwrite|force|reset|revert|roll ?back|truncate|kill|abandon|rm)\b`)

// needsConfirm says whether option n of d waits for Enter: when the agent recommended
// nothing, or the option looks destructive.
func needsConfirm(d api.DecisionView, n int) bool {
	return d.Recommendation == "" || reDestructive.MatchString(d.Options[n-1])
}

// A desk question with options is answered in the dock as a decision is. It takes the
// place of one under its id negated, so the two never collide: questionView is the
// question as a decision, and answerables the decisions and the questions together.

// questionView is a desk question in a decision's shape, under the id -q.ID.
func questionView(q store.Question) api.DecisionView {
	return api.DecisionView{Decision: store.Decision{ID: -q.ID, Question: q.Text, Options: q.Options, Recommendation: q.Recommendation, Created: q.Created},
		Agent: "front desk", Lane: fmt.Sprintf("Q%d", q.ID)}
}

// answerables are the open decisions, then the desk's open questions.
func (m *Model) answerables() []api.DecisionView {
	out := append([]api.DecisionView(nil), m.decisions...)
	for _, q := range m.questions {
		out = append(out, questionView(q))
	}
	return out
}

// dockDecisions is the open decisions and questions in the order the dock shows them.
func (m *Model) dockDecisions(items []dockItem) []api.DecisionView {
	byID := map[int64]api.DecisionView{}
	for _, d := range m.answerables() {
		byID[d.ID] = d
	}
	var out []api.DecisionView
	for _, it := range items {
		if d, ok := byID[it.decision]; ok && it.decision != 0 {
			out = append(out, d)
		}
	}
	return out
}

// focusedDecision is the decision in focus, if it is still open.
func (m *Model) focusedDecision() (api.DecisionView, bool) {
	for _, d := range m.answerables() {
		if m.focusDecision != 0 && d.ID == m.focusDecision {
			return d, true
		}
	}
	return api.DecisionView{}, false
}

// moveFocus steps through input, then each decision, then back to the input; step is
// 1 for Tab and -1 for Shift-Tab. It reports whether there was anywhere to go.
func (m *Model) moveFocus(step int) bool {
	ds := m.dockDecisions(m.dockItems())
	if len(ds) == 0 {
		m.focusInput()
		return false
	}
	// Positions: 0 is the input, i+1 is decision i.
	pos := 0
	for i, d := range ds {
		if d.ID == m.focusDecision {
			pos = i + 1
		}
	}
	pos = (pos + step + len(ds) + 1) % (len(ds) + 1)
	if pos == 0 {
		m.focusInput()
		return true
	}
	m.focusDecision, m.confirm = ds[pos-1].ID, 0
	m.input.Blur()
	return true
}

func (m *Model) focusInput() {
	m.focusDecision, m.confirm = 0, 0
	m.input.Focus()
}

// decisionKey handles a key while a decision has the focus.
func (m *Model) decisionKey(msg tea.KeyMsg) tea.Cmd {
	d, ok := m.focusedDecision()
	if !ok {
		m.focusInput()
		return nil
	}
	switch msg.Type {
	case tea.KeyTab:
		m.moveFocus(1)
	case tea.KeyShiftTab:
		m.moveFocus(-1)
	case tea.KeyEsc:
		m.focusInput()
	case tea.KeyEnter:
		if m.confirm != 0 {
			return m.answerOption(d, m.confirm)
		}
		// No option chosen: answer in the person's own words, from the input.
		m.focusInput()
		if d.ID < 0 {
			m.input.SetValue(fmt.Sprintf("/reply %d ", -d.ID))
		} else {
			m.input.SetValue(fmt.Sprintf("/answer %d ", d.ID))
		}
		m.input.CursorEnd()
	case tea.KeyRunes:
		if len(msg.Runes) != 1 || msg.Alt {
			return nil
		}
		n, err := strconv.Atoi(string(msg.Runes))
		if err != nil || n < 1 || n > len(d.Options) {
			return nil
		}
		if needsConfirm(d, n) && m.confirm != n {
			m.confirm = n
			return nil
		}
		return m.answerOption(d, n)
	}
	return nil
}

// answerOption sends the person's pick through the same call /answer uses, and takes the
// decision out of the dock at once.
func (m *Model) answerOption(d api.DecisionView, n int) tea.Cmd {
	m.focusInput()
	if d.ID < 0 {
		return m.replyQuestion(-d.ID, d.Options[n-1])
	}
	m.add(Line{Kind: KindYou, Text: fmt.Sprintf("answer to decision %d: %d. %s", d.ID, n, d.Options[n-1])})
	var rest []api.DecisionView
	for _, o := range m.decisions {
		if o.ID != d.ID {
			rest = append(rest, o)
		}
	}
	m.decisions = rest
	return m.answer(d.ID, strconv.Itoa(n))
}

// decisionHeight is the rows decisionRows needs to show every option.
func decisionHeight(d api.DecisionView) int {
	n := 3 + len(d.Options)
	if d.Recommendation != "" {
		n++
	}
	return n
}

// decisionQuestionRows is the question as markdown, wrapped to width, cut to room rows
// with a pointer to the full text when it is longer.
func decisionQuestionRows(d api.DecisionView, width, room int) []string {
	lines := strings.Split(strings.Trim(renderMarkdown(d.Question, width), "\n"), "\n")
	room = max(1, min(room, 12))
	if len(lines) <= room {
		return lines
	}
	if room == 1 {
		return lines[:1]
	}
	more := styleInfo.Render(fmt.Sprintf("… %d more lines: /decisions", len(lines)-(room-1)))
	return append(lines[:room-1], more)
}

// decisionRows is the focused decision, shown in place of the input: the question as
// markdown, its options numbered, the recommendation, and the keys; or the confirmation
// it waits on. The options come first when the room is short.
func (m *Model) decisionRows(d api.DecisionView, room int) []string {
	rows := []string{
		styleDecision.Render(fmt.Sprintf("? decision %d", d.ID)) + styleInfo.Render(fmt.Sprintf(" · %s · %s", d.Agent, d.Lane)),
	}
	if d.ID < 0 {
		rows[0] = styleDecision.Render(fmt.Sprintf("? question Q%d", -d.ID)) + styleInfo.Render(" · the front desk asked")
	}
	shown := len(d.Options)
	// The header, one question row, the keys, and a row for "more options" or the recommendation.
	if over := 1 + 1 + shown + 2 - room; over > 0 {
		shown = max(0, shown-over-1)
	}
	spare := room - (1 + 1 + shown + 1)
	if shown < len(d.Options) {
		spare--
	}
	if d.Recommendation != "" {
		spare--
	}
	for _, l := range decisionQuestionRows(d, max(10, m.width-2), 1+max(0, spare)) {
		rows = append(rows, "  "+l)
	}
	for i, o := range d.Options[:shown] {
		rows = append(rows, fmt.Sprintf("  %s %s", styleHead.Render(fmt.Sprintf("%d.", i+1)), inline(oneLine(o))))
	}
	if shown < len(d.Options) {
		rows = append(rows, styleInfo.Render(fmt.Sprintf("  +%d more options: /answer %d <number>", len(d.Options)-shown, d.ID)))
	}
	if d.Recommendation != "" {
		rows = append(rows, styleInfo.Render("  recommends: "+oneLine(d.Recommendation)))
	}
	var keys string
	switch {
	case m.confirm != 0:
		keys = pal.warn.Render(fmt.Sprintf("Answer %d. %s? Enter to confirm · Esc back", m.confirm, oneLine(d.Options[m.confirm-1])))
	case len(d.Options) == 0:
		keys = styleInfo.Render("Enter answer in your words · Esc back · Tab next")
	default:
		keys = styleInfo.Render(fmt.Sprintf("1-%d answer · Esc back · Enter own words · Tab next", min(len(d.Options), 9)))
	}
	return append(rows, keys)
}

// keysWithDecisions adds Tab to the keys line when decisions are waiting.
func keysWithDecisions(keys []string, items []dockItem) []string {
	for _, it := range items {
		if it.decision != 0 {
			return append(keys, "Tab decisions")
		}
	}
	return keys
}

// replyQuestion answers a desk question with the person's words, the same way the web
// does: a question the daemon's desk asked (it has a turn) is a reply to that desk,
// which quotes the question and clears it; one this chat's desk asked goes to this desk
// with the question quoted, and is marked answered with the words.
func (m *Model) replyQuestion(id int64, words string) tea.Cmd {
	var q store.Question
	var rest []store.Question
	for _, o := range m.questions {
		if o.ID == id && o.State == store.QuestionOpen {
			q = o
		} else {
			rest = append(rest, o)
		}
	}
	// A question the dock does not hold open (a wrong id, or a read that failed) is never
	// guessed at: which desk asked it decides where the answer goes.
	if q.ID == 0 {
		m.add(Line{Kind: KindError, Text: fmt.Sprintf("no open question %d", id)})
		return nil
	}
	// It leaves the dock now, and comes back if the answer cannot be delivered.
	m.questions = rest
	m.add(Line{Kind: KindYou, Text: fmt.Sprintf("answer to question Q%d: %s", id, words)})
	ws := m.workspace.ID
	if q.Turn > 0 {
		return func() tea.Msg {
			if _, err := m.api.DeskReply(m.ctx, ws, words, id); err != nil {
				return questionFailedMsg{q: q, err: err}
			}
			return lineMsg{Kind: KindInfo, Text: fmt.Sprintf("Answered question Q%d; the front desk in the daemon has it.", id)}
		}
	}
	// This chat's desk gets the words whether or not marking the question answered works.
	mark := func() tea.Msg {
		if _, err := m.api.AnswerQuestion(m.ctx, id, api.QuestionAnswer{Answer: words}); err != nil {
			return questionFailedMsg{q: q, err: err, delivered: true}
		}
		return nil
	}
	return tea.Batch(mark, m.send(fmt.Sprintf("[Replying to your question %d: %s]\n\n%s", id, oneLine(q.Text), words)))
}

// questionFailedMsg is an answer to a desk question that could not be recorded: the
// question goes back in the dock. delivered says the desk already has the words.
type questionFailedMsg struct {
	q         store.Question
	err       error
	delivered bool
}

// onQuestionFailed puts the question back in the dock and says what happened.
func (m *Model) onQuestionFailed(msg questionFailedMsg) {
	if !slices.ContainsFunc(m.questions, func(o store.Question) bool { return o.ID == msg.q.ID }) {
		m.questions = append(m.questions, msg.q)
	}
	what := "Not sent"
	if msg.delivered {
		what = "The desk has your answer, but it could not be marked answered"
	}
	m.add(Line{Kind: KindError, Text: fmt.Sprintf("%s: %v. Question Q%d is back in the dock.", what, msg.err, msg.q.ID)})
}
