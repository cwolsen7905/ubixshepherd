package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// shepherd question: what the front desk asked the person, tracked until answered or
// skipped (docs/desk-questions.md). The desk opens a question when a reply asks the
// person something and marks it answered when a main-chat reply covers it. Skipping is
// the person's: the daemon refuses it from the desk outside a turn they started.
func runQuestion(ctx context.Context, env Env, args []string) error {
	sub := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	fs := flags("question "+sub, env)
	asJSON := fs.Bool("json", false, "print JSON")
	all := fs.Bool("all", false, "list: include answered and skipped questions")
	topic := fs.Int64("topic", 0, "open: the topic the question belongs to (the turn's topic by default)")
	turn := fs.Int64("turn", 0, "open: the desk turn it is asked in (the turn in progress by default)")
	lane := fs.Int64("lane", 0, "open: the lane the question is about (optional)")
	item := fs.Int64("item", 0, "open: the next-up item the question is about (optional)")
	repo := fs.String("repo", "", "open: the repo it is about (taken from the lane or item by default)")
	var options textFlag
	fs.Var(&options, "option", "open: a choice the person can pick (repeatable)")
	rec := fs.String("recommendation", "", "open: which choice you recommend, and why")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	c, err := dial(ctx, env)
	if err != nil {
		return err
	}
	switch sub {
	case "list", "ls":
		if len(pos) > 0 {
			return errUsage
		}
		state := store.QuestionOpen
		if *all {
			state = ""
		}
		qs, err := c.Questions(ctx, 0, state)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(env, qs)
		}
		if len(qs) == 0 {
			fmt.Fprintln(env.Stdout, "No open questions.")
		}
		for _, q := range qs {
			writeQuestion(env.Stdout, q)
		}
		return nil
	case "open":
		if len(pos) != 1 {
			return errUsage
		}
		q, err := c.OpenQuestion(ctx, api.QuestionOpen{Text: pos[0], Turn: *turn, TopicID: *topic, LaneID: *lane, NextID: *item, Repo: *repo,
			Options: options, Recommendation: *rec})
		if err != nil {
			return err
		}
		return printQuestion(env, q, *asJSON, "opened")
	case "answer", "skip":
		id, err := nextID(pos, 1)
		if err != nil {
			return err
		}
		var q store.Question
		if sub == "answer" {
			q, err = c.AnswerQuestion(ctx, id, api.QuestionAnswer{})
		} else {
			q, err = c.SkipQuestion(ctx, id)
		}
		if err != nil {
			return err
		}
		return printQuestion(env, q, *asJSON, q.State)
	}
	return errUsage
}

func writeQuestion(w io.Writer, q store.Question) {
	about := ""
	if q.Repo != "" {
		about += "  " + q.Repo
	}
	if q.LaneID != 0 {
		about += fmt.Sprintf("  lane %d", q.LaneID)
	}
	if q.NextID != 0 {
		about += fmt.Sprintf("  item %d", q.NextID)
	}
	fmt.Fprintf(w, "Q%d  %s  turn %d%s  %s\n", q.ID, q.State, q.Turn, about, q.Text)
	for i, o := range q.Options {
		mark := ""
		if strings.TrimSpace(o) == strings.TrimSpace(q.Recommendation) {
			mark = "  (recommended)"
		}
		fmt.Fprintf(w, "      %d. %s%s\n", i+1, o, mark)
	}
	if q.Recommendation != "" && !slices.Contains(q.Options, q.Recommendation) {
		fmt.Fprintf(w, "      Recommended: %s\n", q.Recommendation)
	}
	if q.Answer != "" {
		fmt.Fprintf(w, "      Answer: %s\n", q.Answer)
	}
}

func printQuestion(env Env, q store.Question, asJSON bool, what string) error {
	if asJSON {
		return printJSON(env, q)
	}
	fmt.Fprintf(env.Stdout, "Question %d %s.\n", q.ID, what)
	return nil
}
