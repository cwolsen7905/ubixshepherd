package desk

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/ubixsys/ubixshepherd/internal/store"
)

func TestNeedsYouAsk(t *testing.T) {
	for _, c := range []struct{ name, reply, want string }{
		{"inline item", "Needs you: tell me which files lane 841 is working on, or tell me to close it.\n\nStatus:\n- lane 841 running",
			"tell me which files lane 841 is working on, or tell me to close it."},
		{"numbered, bold heading", "**Needs you:**\n1. Should lane docs widen to web/?\n2. Pick a model for the review: opus or sonnet.\n\nStatus:\n- all green",
			"1. Should lane docs widen to web/?\n2. Pick a model for the review: opus or sonnet."},
		{"item wraps", "Needs you:\n1. Close lane 841, which\n   holds game/**?\n\nBackground follows.",
			"Close lane 841, which holds game/**?"},
		{"tracked items left out", "Needs you:\n1. Approve [!287](https://forge/mr/287): pipeline green.\n2. Answer D410 on the Decisions page.\n3. Keep the old flag?\nStatus:\n- ok",
			"Keep the old flag?"},
		{"an id-shaped word that waits for nothing stays", "Needs you:\n- Should we move the artifacts to S3?\n- Use B2 or R2 for storage?\n- Is F1 the right target?",
			"1. Should we move the artifacts to S3?\n2. Use B2 or R2 for storage?\n3. Is F1 the right target?"},
		{"only tracked", "Needs you:\n1. Approve !287.\n2. Review N255.\n3. Answer decision 12.", ""},
		{"nothing", "Nothing needs you.\n\nStatus:\n- lane a done", ""},
		{"no section", "Here is what I found: three lanes are open.", ""},
		{"prose after list is not asked", "Needs you:\n- Push lane api by hand?\n\nI looked at the logs and they are clean.", "Push lane api by hand?"},
		{"actions are not asks", "Needs you:\n1. Retry the failed job on [the pipeline](https://forge/p/9).\n2. Choose a name for the release.\n3. Approve the docs change.",
			"Choose a name for the release."},
		{"waiting line ends it", "Needs you:\n1. Retry the gate?\n[Waiting on you (2)] D4 decision 4", "Retry the gate?"},
	} {
		t.Run(c.name, func(t *testing.T) {
			waiting := func(id string) bool { return id == "D410" || id == "N255" }
			if got := NeedsYouAsk(c.reply, waiting); got != c.want {
				t.Errorf("NeedsYouAsk =\n%q\nwant\n%q", got, c.want)
			}
		})
	}
}

// forgetful is a desk that asks the person in its reply and, in a turn whose message says
// "remember", also records the question itself, as question_open would.
type forgetful struct {
	st    store.Store
	ws    int64
	mu    sync.Mutex
	turns int
}

func (f *forgetful) Turn(ctx context.Context, s Spec, emit func(Line)) error {
	f.mu.Lock()
	f.turns++
	f.mu.Unlock()
	if strings.Contains(s.Message, "remember") {
		turn := int64(0)
		// The turn being answered is the newest person's message.
		if es, err := f.st.DeskEvents(ctx, f.ws, 0, 1000); err == nil {
			for _, e := range es {
				if e.Kind == store.DeskUser {
					turn = e.Seq
				}
			}
		}
		if _, err := f.st.AddQuestion(ctx, store.Question{WorkspaceID: f.ws, Turn: turn, Text: "Merge it now?", Options: []string{"yes", "no"}, Recommendation: "yes"}); err != nil {
			return err
		}
	}
	emit(Line{Kind: store.DeskAssistant, Text: "Checking the lanes."})
	reply := "Needs you: tell me which files lane 841 is working on, or tell me to close it.\n\nStatus:\n- lane 841 holds game/**"
	if strings.Contains(s.Message, "quiet") {
		reply = "Nothing needs you.\n\nStatus:\n- all green"
	}
	emit(Line{Kind: store.DeskAssistant, Text: reply})
	return nil
}

// A desk that asks the person something in its reply without calling question_open still
// leaves a question in Waiting on you: Shepherd records it from the "Needs you:" section,
// marked as its own, under the turn, and in the feed. A desk that did record one gets no
// second, and a reply that asks nothing records nothing.
func TestForgottenQuestionIsRecorded(t *testing.T) {
	var f *forgetful
	r := newRig(t, func(o *Options) {
		f = &forgetful{st: o.Store}
		o.Agent = f
	})
	f.ws = r.ws.ID
	d := r.desk(t)
	ctx := context.Background()

	turn, _, err := d.Send(ctx, "what is lane 841 doing?")
	if err != nil {
		t.Fatal(err)
	}
	r.waitEnded(t, 1)
	qs, err := r.st.Questions(ctx, r.ws.ID, store.QuestionOpen)
	if err != nil {
		t.Fatal(err)
	}
	if len(qs) != 1 {
		t.Fatalf("questions after a forgetful turn: %+v", qs)
	}
	q := qs[0]
	if !q.Auto || q.Turn != turn || q.Text != "tell me which files lane 841 is working on, or tell me to close it." {
		t.Errorf("recorded: %+v (turn %d)", q, turn)
	}
	feed, _ := r.st.Feed(ctx, 0, 100)
	found := false
	for _, it := range feed {
		found = found || (it.Kind == store.FeedQuestion && it.Ref == q.ID && strings.HasPrefix(it.Text, "Q"))
	}
	if !found {
		t.Errorf("no question_asked feed item: %+v", feed)
	}

	// A later turn that asks the same again (the desk repeats what waits at each wake-up)
	// records no copy.
	if _, _, err := d.Send(ctx, "and now?"); err != nil {
		t.Fatal(err)
	}
	r.waitEnded(t, 2)
	if again, _ := r.st.Questions(ctx, r.ws.ID, ""); len(again) != 1 {
		t.Errorf("a repeated ask was recorded again: %+v", again)
	}

	// Answered, then asked again in other case and punctuation: taken for the old one.
	q0, _ := r.st.Questions(ctx, r.ws.ID, store.QuestionOpen)
	if _, err := r.st.CloseQuestion(ctx, q0[0].ID, store.QuestionSkipped, 0, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.Send(ctx, "and again?"); err != nil {
		t.Fatal(err)
	}
	r.waitEnded(t, 3)
	if again, _ := r.st.Questions(ctx, r.ws.ID, ""); len(again) != 1 {
		t.Errorf("a skipped ask was recorded again: %+v", again)
	}

	// The desk that remembers: its own question stands alone.
	if _, _, err := d.Send(ctx, "remember to ask"); err != nil {
		t.Fatal(err)
	}
	r.waitEnded(t, 4)
	// Nothing asked: nothing recorded.
	if _, _, err := d.Send(ctx, "quiet please"); err != nil {
		t.Fatal(err)
	}
	r.waitEnded(t, 5)
	all, _ := r.st.Questions(ctx, r.ws.ID, "")
	if len(all) != 2 || all[1].Auto || all[1].Text != "Merge it now?" {
		t.Errorf("questions after three turns: %+v", all)
	}
}

func TestSameTextIgnoresCaseAndPunctuation(t *testing.T) {
	if sameText("Close lane 841?\n(or keep it)") != sameText("close lane 841 or keep it.") {
		t.Error("case, punctuation and line breaks made a new ask")
	}
	if sameText("Close lane 841?") == sameText("Close lane 842?") {
		t.Error("different asks are the same")
	}
}
