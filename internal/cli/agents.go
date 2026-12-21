package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/ubixsys/ubixshepherd/internal/agentauth"
	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/dispatch"
)

// runAgents is `shepherd agents`: the agent CLIs' sign-ins on the daemon
// (docs/agent-signin.md), signing one in or out, and setting Cursor up.
func runAgents(ctx context.Context, env Env, args []string) error {
	sub := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "list":
		return agentsList(ctx, env, args)
	case "login":
		return agentsLogin(ctx, env, args)
	case "logout":
		return agentsLogout(ctx, env, args)
	case "setup":
		return agentsSetup(env, args)
	}
	return errUsage
}

// agentsList prints each agent Shepherd can sign in, with what the daemon keeps for this
// caller and its tenant.
func agentsList(ctx context.Context, env Env, args []string) error {
	fs := flags("agents list", env)
	asJSON := fs.Bool("json", false, "print JSON")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return errUsage
	}
	c, err := dial(ctx, env)
	if err != nil {
		return err
	}
	l, err := c.AgentSignIns(ctx)
	if err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(env.Stdout).Encode(l)
	}
	for _, a := range l.Agents {
		fmt.Fprintf(env.Stdout, "%s on %s: %s\n", a.Agent, a.Machine, signInLine(a))
	}
	return nil
}

// signInLine says what the daemon keeps for this caller ("you") and for its tenant, by
// kind and when it was set, never the value: both are listed, so an empty one is not
// taken for the other.
func signInLine(a api.AgentSignIn) string {
	state := func(s *api.SignInState) string {
		if s == nil {
			return "none"
		}
		kind := a.Kinds[s.Kind]
		if kind == "" {
			kind = s.Kind
		}
		return fmt.Sprintf("%s, set %s", kind, s.Set.Local().Format("2006-01-02 15:04"))
	}
	var parts []string
	if a.ForUser {
		parts = append(parts, "you: "+state(a.User))
	}
	parts = append(parts, "this tenant: "+state(a.Tenant))
	line := strings.Join(parts, "; ")
	if a.User == nil && a.Tenant == nil {
		line += " (none kept by Shepherd: the CLI's own login, if any, is used; sign in with: shepherd agents login " + a.Agent + ")"
	}
	return line
}

// agentsLogin keeps a key or token for the agent, read from standard input: never from
// the command line, where ps and shell history would show it.
func agentsLogin(ctx context.Context, env Env, args []string) error {
	fs := flags("agents login", env)
	scope := fs.String("scope", "", "user (your own) or tenant (everyone's in the tenant; an admin's); default your own when you are signed in as a user, else the tenant's")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 1 {
		return errors.New("the key or token is read from standard input, never the command line: shepherd agents login claude < file, or paste it when asked")
	}
	if len(pos) != 1 {
		return errUsage
	}
	a, ok := agentauth.For(pos[0])
	if !ok {
		return agentauth.Unknown(pos[0])
	}
	value, err := readSignIn(env, a)
	if err != nil {
		return err
	}
	// Check it here too, so a mistake is said before the daemon is asked.
	if _, _, err := a.Value(value); err != nil {
		return err
	}
	c, err := dial(ctx, env)
	if err != nil {
		return err
	}
	got, err := c.SignInAgent(ctx, a.Name, api.SetAgentSignIn{Value: value, Scope: *scope})
	if err != nil {
		return err
	}
	fmt.Fprintf(env.Stdout, "%s on %s: %s\n", a.Name, got.Machine, signInLine(got))
	return nil
}

// readSignIn reads the value: asked for without echo on a terminal, else the first line
// of standard input.
func readSignIn(env Env, a agentauth.Agent) (string, error) {
	if env.Interactive {
		fmt.Fprintf(env.Stderr, "Paste an Anthropic API key or a token from claude setup-token for %s (not shown): ", a.Label)
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(env.Stderr)
		return string(b), err
	}
	line, err := bufio.NewReader(env.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", errors.New("no key or token on standard input")
	}
	return strings.TrimSpace(line), nil
}

// agentsLogout forgets the agent's sign-in.
func agentsLogout(ctx context.Context, env Env, args []string) error {
	fs := flags("agents logout", env)
	scope := fs.String("scope", "", "user (your own) or tenant (the tenant's; an admin's); default as for login")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errUsage
	}
	a, ok := agentauth.For(pos[0])
	if !ok {
		return agentauth.Unknown(pos[0])
	}
	c, err := dial(ctx, env)
	if err != nil {
		return err
	}
	got, err := c.SignOutAgent(ctx, a.Name, api.RemoveAgentSignIn{Scope: *scope})
	if err != nil {
		return err
	}
	fmt.Fprintf(env.Stdout, "%s on %s: %s\n", a.Name, got.Machine, signInLine(got))
	return nil
}

// agentsSetup is `shepherd agents setup cursor`: give Cursor the worker tools.
func agentsSetup(env Env, args []string) error {
	if len(args) != 1 || args[0] != "cursor" {
		return errUsage
	}
	if env.Exe == "" {
		return errors.New("cannot find this binary's path")
	}
	changed, err := dispatch.SetupCursor(env.Exe)
	if err != nil {
		return err
	}
	if !changed {
		fmt.Fprintf(env.Stdout, "%s already has Shepherd's worker server\n", dispatch.CursorConfig())
		return nil
	}
	fmt.Fprintf(env.Stdout, "added shepherd-worker to %s (other servers untouched)\n", dispatch.CursorConfig())
	fmt.Fprintln(env.Stdout, "It serves tools only to agents Shepherd starts; in your own Cursor sessions it reports that it has no run.")
	return nil
}
