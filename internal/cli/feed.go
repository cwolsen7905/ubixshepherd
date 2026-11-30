package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/client"
	"github.com/ubixsys/ubixshepherd/internal/redact"
)

// runFeed prints the daemon's feed (docs/cli.md): the newest items, and with --follow each
// new one as it happens, through the HTTP API like any other client.
func runFeed(ctx context.Context, env Env, args []string) error {
	fs := flags("feed", env)
	limit := fs.Int("limit", 20, "how many of the newest items to show first (0: none)")
	follow := fs.Bool("follow", false, "then print each new item as it happens, until Ctrl-C")
	asJSON := fs.Bool("json", false, "print one JSON object per item")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return errUsage
	}
	if *limit < 0 {
		return errors.New("--limit must not be negative")
	}
	c, err := dial(ctx, env)
	if err != nil {
		return err
	}
	items, last, err := feedTail(ctx, c, *limit)
	if err != nil {
		return err
	}
	for _, e := range items {
		if err := printFeedItem(env, e, *asJSON); err != nil {
			return err
		}
	}
	if !*follow {
		if len(items) == 0 && !*asJSON {
			fmt.Fprintln(env.Stdout, "the feed is empty")
		}
		return nil
	}
	err = c.FollowFeed(ctx, last, client.FollowOptions{}, func(e api.FeedEvent) error {
		return printFeedItem(env, e, *asJSON)
	})
	if ctx.Err() != nil {
		return nil // Ctrl-C: the way a follow ends
	}
	return err
}

// feedMaxWindow bounds how far back feedTail looks for the newest items. The feed's ids
// are shared by every tenant, so a tenant's newest n items can lie further back than n ids.
const feedMaxWindow = 1 << 16

// feedTail returns up to limit of the newest feed items, oldest first, and the id to
// follow after.
func feedTail(ctx context.Context, c *client.Client, limit int) ([]api.FeedEvent, int64, error) {
	head, err := c.Feed(ctx, -1)
	if err != nil {
		return nil, 0, err
	}
	last := head.Last
	if limit == 0 {
		return nil, last, nil
	}
	for window := int64(limit); ; window *= 4 {
		after := max(last-window, 0)
		var got []api.FeedEvent
		for next := after; ; {
			f, err := c.Feed(ctx, next)
			if err != nil {
				return nil, 0, err
			}
			if len(f.Items) == 0 {
				break
			}
			for i, it := range f.Items {
				got = append(got, api.FeedEvent{FeedItem: it, Event: f.Event(i)})
			}
			if f.Last <= next {
				break
			}
			next = f.Last
		}
		if len(got) >= limit || after == 0 || window >= feedMaxWindow {
			if n := len(got); n > 0 {
				last = max(last, got[n-1].ID)
			}
			if len(got) > limit {
				got = got[len(got)-limit:]
			}
			return got, last, nil
		}
	}
}

// printFeedItem prints one item: its time (24-hour, local), its event and its text, or
// with asJSON the item as one line of JSON. The text can quote agent output, so it is
// redacted, as the chat's feed is.
func printFeedItem(env Env, e api.FeedEvent, asJSON bool) error {
	e.Text = redact.String(e.Text)
	if asJSON {
		b, err := json.Marshal(e)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(env.Stdout, string(b))
		return err
	}
	text := strings.ReplaceAll(strings.TrimSpace(e.Text), "\n", " ")
	_, err := fmt.Fprintf(env.Stdout, "%s  %-17s %s\n", e.Created.Local().Format("2006-01-02 15:04:05"), e.Event, text)
	return err
}
