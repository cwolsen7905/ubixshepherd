package desk

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/redact"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// A desk reply that asks the person something opens with its "Needs you:" section
// (FormatBrief). The desk is told to record such a question with question_open, but a
// model forgets; when a turn ends having recorded none, Shepherd records one from that
// section itself, so nothing the person is asked is lost (docs/desk-questions.md).

// tracked matches an item that names something already waiting on the person by its own
// record: a merge request (!287), or a decision, question or request by number. Such an
// item is in Waiting on you already.
var tracked = regexp.MustCompile(`![0-9]+\b|(?i:\b(?:decision|question|request)s?\s+#?\d+\b)`)

// shortID matches a token shaped like a waiting item's id (D410, Q12, N255). Only one that
// names an item waiting now counts as tracked, so "S3" or "B2" in a question stays.
var shortID = regexp.MustCompile(`\b[DQRNWBSF]\d+\b`)

// listItem matches a numbered or bulleted list item and keeps its text.
var listItem = regexp.MustCompile(`^(?:\d+[.)]|[-*+])\s+(.*)$`)

// NeedsYouAsk is what a reply asks the person in its "Needs you:" section, as the text of
// a desk question: its one item, or its items as a numbered list. Items naming something
// already waiting are left out: a merge request or a numbered decision, question or request
// (tracked), or an id for which waiting reports true. It is "" when the reply has no such
// section, says "Nothing needs you.", or names only tracked items.
func NeedsYouAsk(reply string, waiting func(id string) bool) string {
	lines := strings.Split(strings.ReplaceAll(reply, "\r\n", "\n"), "\n")
	start := -1
	var items []string
	for i, l := range lines {
		head := strings.TrimLeft(strings.TrimSpace(l), "#>*_ ")
		if rest, ok := cutFold(head, NeedsYouOpening); ok {
			start = i
			if rest = strings.TrimSpace(strings.TrimLeft(rest, "*_ ")); rest != "" {
				items = append(items, rest)
			}
			break
		}
	}
	if start < 0 {
		return ""
	}
	gap := false
	for _, l := range lines[start+1:] {
		t := strings.TrimSpace(l)
		if t == "" {
			gap = len(items) > 0
			continue
		}
		plain := strings.TrimLeft(t, "#>*_ ")
		if _, ok := cutFold(plain, "Status:"); ok || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "[Waiting on you") {
			break
		}
		if m := listItem.FindStringSubmatch(t); m != nil {
			items = append(items, strings.TrimSpace(m[1]))
			gap = false
			continue
		}
		if gap || len(items) == 0 {
			// Prose after the list, or before any item: not part of what is asked.
			if len(items) > 0 {
				break
			}
			items = append(items, t)
			continue
		}
		items[len(items)-1] += " " + t
	}
	var asked []string
	for _, it := range items {
		it = strings.TrimSpace(it)
		if it == "" || tracked.MatchString(it) {
			continue
		}
		named := false
		for _, id := range shortID.FindAllString(it, -1) {
			named = named || (waiting != nil && waiting(id))
		}
		if !named {
			asked = append(asked, it)
		}
	}
	switch len(asked) {
	case 0:
		return ""
	case 1:
		return asked[0]
	}
	var b strings.Builder
	for i, it := range asked {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(strconv.Itoa(i+1) + ". " + it)
	}
	return b.String()
}

// cutFold is strings.CutPrefix ignoring case.
func cutFold(s, prefix string) (string, bool) {
	if len(s) < len(prefix) || !strings.EqualFold(s[:len(prefix)], prefix) {
		return s, false
	}
	return s[len(prefix):], true
}

// recordAsked records the question a finished turn's reply asks the person when the desk
// recorded none in the turn: its "Needs you:" section (NeedsYouAsk), marked Auto, filed
// under the turn's topic, and told to the feed. A reply that repeats an open question's
// text records nothing more: the desk repeats what still waits at every wake-up.
// Failures are logged; the reply stands.
func (d *Desk) recordAsked(ctx context.Context, t turn, replies []string) {
	o := d.m.o
	if !slices.ContainsFunc(replies, func(r string) bool { return NeedsYouAsk(r, nil) != "" }) {
		return
	}
	ids := map[string]bool{}
	if w := d.waiting(ctx); w != nil {
		for _, it := range w.Items {
			ids[it.ID] = true
		}
	}
	asked := ""
	// The reply to the person is the turn's last message; earlier ones are the desk
	// thinking aloud between tools.
	for i := len(replies) - 1; i >= 0 && asked == ""; i-- {
		asked = NeedsYouAsk(replies[i], func(id string) bool { return ids[id] })
	}
	if asked == "" {
		return
	}
	qs, err := o.Store.Questions(ctx, d.ws.ID, "")
	if err != nil {
		o.Log.Warn("desk: read the questions of a turn", "workspace", d.ws.Name, "err", err)
		return
	}
	same := oneSpace(redact.String(asked))
	for _, q := range qs {
		if q.Turn == t.id || (q.State == store.QuestionOpen && oneSpace(q.Text) == same) {
			return
		}
	}
	topic := t.topic
	if l, err := o.Store.TopicOf(ctx, store.TopicTurn, strconv.FormatInt(t.id, 10)); err == nil {
		topic = l.TopicID
	}
	q, err := o.Store.AddQuestion(ctx, store.Question{WorkspaceID: d.ws.ID, Turn: t.id, TopicID: topic, Text: redact.String(asked), Auto: true})
	if err != nil {
		o.Log.Warn("desk: record the question a reply asked", "workspace", d.ws.Name, "turn", t.id, "err", err)
		return
	}
	o.Log.Info("desk: recorded the question a reply asked without question_open", "workspace", d.ws.Name, "turn", t.id, "question", q.ID)
	if err := o.Store.AddFeed(ctx, store.FeedQuestion, redact.String(api.QuestionAskedLine(q)), q.ID); err != nil {
		o.Log.Warn("desk: record a question in the feed", "question", q.ID, "err", err)
	}
}

// oneSpace is s with its runs of white space as one space, for comparing texts.
func oneSpace(s string) string { return strings.Join(strings.Fields(s), " ") }
