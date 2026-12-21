// Package cli is the shepherd command. Every command except daemon is a client of the
// HTTP API, so the CLI behaves the same against a local or a remote daemon.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/ubixsys/ubixshepherd/internal/client"
	"github.com/ubixsys/ubixshepherd/internal/paths"
	"github.com/ubixsys/ubixshepherd/internal/remote"
)

// Env is what a command runs against, so tests can supply their own.
type Env struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	// Interactive is true when Stdin is a terminal a person can answer prompts on.
	Interactive bool
	Layout      paths.Layout
	Cwd         string
	// Exe is this binary, used to start a daemon in the background. Autostart says
	// whether commands may do that when no daemon answers.
	Exe       string
	Autostart bool
	// Client names this caller in the daemon's log: cli, mcp or hook.
	Client string
	// Remote is the daemon on another machine this command line is aimed at, or nil for
	// the local one. Run sets it from --host, $SHEPHERD_HOST or hosts.yaml; a command run
	// by another (an MCP tool) inherits it, and so shares the one tunnel.
	Remote *remoteHost
	// Tenant is --tenant: the slug of the tenant the daemon acts in for this command
	// line, sent with every request; empty leaves the choice to the daemon.
	Tenant string
	// Worker is --worker: the worker of the controller (the daemon this command line
	// calls) that every request goes through, so the command reads and acts on that
	// worker's lanes and runs; workerScope are --workspace and --repo, which stand for a
	// current directory the worker has.
	Worker      string
	workerScope [2]string
	// actKey names this command line's actions through the worker, and retry is the
	// command that runs it again with the same key (retryCommand).
	actKey, retry string
	// selected says Run has already applied the global options to this Env.
	selected bool
}

type command struct {
	name    string
	summary string
	usage   string
	run     func(ctx context.Context, env Env, args []string) error
}

// errUsage asks Main to print the command's usage and exit 2.
var errUsage = errors.New("usage")

// errSilent exits 1 after the command has already said why.
var errSilent = errors.New("silent")

// errHeld says a run was not started but kept to start by itself (the daemon is
// restarting). It exits ExitHeld, so a script can tell it from a start and from a failure.
var errHeld = errors.New("held")

// ExitHeld is the exit status of a command whose run was held, not started.
const ExitHeld = 3

func commands() []command {
	return []command{
		{"chat", "The one conversation: talk to Shepherd's front desk, with the swarm's events in the thread",
			"shepherd chat [--model M]", runChat},
		{"web", "Sign a browser in to the web UI the daemon serves (a one-time link)",
			"shepherd web [--print] [--sign-out-all]", runWeb},
		{"daemon", "Run or manage the daemon (start, stop, restart, status, install, uninstall)",
			"shepherd daemon [run | start | stop | restart [--drain [--timeout 10m]] | status | install | uninstall]", runDaemon},
		{"init", "Register a workspace and choose which of its repos Shepherd manages",
			"shepherd init [dir] [--name NAME] [--yes | --all | --only a,b] [--prune]", runInit},
		{"repo", "See, add and remove the repos Shepherd manages, with no restart and no init, and read their files",
			"shepherd repo list [--json] | add <path|name>... [--workspace W] | remove <name> [--why TEXT] [--workspace W] | scan [workspace] [--json] | files <repo> [path] [--ref R] [--lane L] [--json] | search <repo> <pattern> [path] [--ref R] [--lane L] [--regex] [--ignore-case] [--max N] [--json] | cat <repo> <path> [--ref R] [--lane L] [--offset N] [--limit N] [--max BYTES] [--json]", runRepo},
		{"workspace", "Rename a registered workspace, without running init again",
			"shepherd workspace rename <name|path> <new-name>", runWorkspace},
		{"lane", "Open, list and close lanes: a branch and worktree per stream of work",
			"shepherd lane open <name> --scope '<globs>' [--branch B] [--repo R] [--item N] | list [--all] [--json] | close [name] [--force] | scope [lane] --add G --remove G | review [--repo R] [--only V] | diff [lane] [--repo R] [--stat | --files | --file P] [--since SHA --until SHA] [--json] | ship [lane] [--repo R] | run [lane] --agent claude|copilot|cursor|opencode [--model M] [--effort E] [--new] [--detach] \"task\"", runLane},
		{"run", "Agent runs: list, show, follow, continue, attach to, stop and dismiss them; see why one failed and fix it", "shepherd run list [--all] | show <id> | status <id> [--json] | logs [-f] <id> | continue <id> \"message\" [--model M] [--effort E] [--detach] | attach <id> | stop <id> | diff <id> [--files | --file P] | dismiss <id> | undismiss <id> | why <id> | fix <id> <action> [--agent A] [--model M]", runRun},
		{"models", "Which models each agent may run in a repo, what each is for, and the default model and effort",
			"shepherd models [--repo R] [--agent A] [--json]", runModels},
		{"stats", "Tokens, context sizes and cost over a range of days: by agent and model, by lane, and the front desk",
			"shepherd stats [--days N | --from DAY --to DAY] [--json]", runStats},
		{"hook", "Install or check the pre-push hook that keeps a lane's pushes in its scope",
			"shepherd hook install | uninstall | status [--repo R]", runHook},
		{"fold", "Import lanes from a coordination file, keep its view, and find stale worktrees",
			"shepherd fold import [--repo R] [--file F] [--adopt BRANCH] [--apply] | view [--repo R] [--write] | retire <worktree>... [--repo R] | gc [--json]", runFold},
		{"next", "The next-up list: work that is planned but not being acted on",
			"shepherd next [list] [--all] [--json] | add \"title\" [--approved] [--repo R] [--plan P] [--lane L] [--note N] | show <id> | approve|defer|drop|done <id> | move <id> top|up|down | link <id> --lane L [--repo R] | update <id> [--title T] [--note N] [--plan P] [--repo R] [--lane L] [--state S] [--move M] | seed [--dry-run]", runNext},
		{"group", "Groups of repos: what is going on in each, and a group's approved brief",
			"shepherd group [list] [--json] | brief <group> [--json]", runGroup},
		{"topic", "The matters the front desk's thread is about: name them, tie work to them, clear what is settled",
			"shepherd topic [list] [--all] [--json] | show <id|title> | new \"title\" [--summary S] [--lane L|--item N|...] | set <id|title> --turn T|--feed F|--item N|--lane L|--run R|--decision D|--request Q [--summary S] | rename <id> \"title\" | merge <id> <into> | move <id> --lane L|... | clear <id|title> | reopen <id|title>", runTopic},
		{"question", "What the front desk asked you, tracked until answered or skipped",
			"shepherd question [list] [--all] [--json] | open \"text\" [--option O]... [--recommendation R] [--turn T] [--topic N] | answer <id> | skip <id>", runQuestion},
		{"links", "Clickable forge URLs for merge requests, review threads, pipelines and jobs",
			"shepherd links thread <mr_iid> <discussion_id> | mr <iid> | pipeline <id> | job <id> [--repo R]", runLinks},
		{"desk", "The front desk's conversation log: one line per turn, to study what was signal and what was noise",
			"shepherd desk log [--since WHEN] [--until WHEN] [--workspace ID] | log --summary [--json]", runDesk},
		{"keep-going", "Let the front desk carry on with what is already approved, within limits, until a decision needs you",
			"shepherd keep-going on [--cap USD] [--runs N] [--idle HOURS] | off | status   (each takes --json)", runKeepGoing},
		{"crook", "Why Shepherd did, held or refused something: Crook's verdict log",
			"shepherd crook why <id> | why run <id> | why lane <name> | log [--rule R] [--action A] | rules [--since 7d]   (each takes --json, --kind, --since, --limit where it lists)", runCrook},
		{"update", "Whether a newer Shepherd release exists, from the daemon's daily check, dismissing its notice, and installing it",
			"shepherd update [status | dismiss | upgrade [--now]]   (each takes --json)", runUpdate},
		{"decision", "The questions agents hold for you: list and answer them",
			"shepherd decision list [--all] | answer <id> \"answer\"", runDecision},
		{"session", "Conversations had outside Shepherd: adopt, list, reopen and ask them",
			"shepherd session import [--repo R] | list [--repo R] | attach <id> | ask <id> \"question\"", runSession},
		{"tag", "Reserve release versions, so no two lanes take the same one",
			"shepherd tag reserve major|minor|patch [--lane L | --no-lane] [--repo R] | list | release <tag>", runTag},
		{"request", "Requests between lanes: list them, route the ones Shepherd cannot, close stale ones",
			"shepherd request list [--all] | route <id> --lane L [--agent A] | close <id> [--why TEXT]", runRequest},
		{"standards", "Standards packs: the rules every agent is told, the same way, and the repo's own that win over them",
			"shepherd standards list | show [dir] | init   (each takes --json)", runStandards},
		{"artifact", "Files agents wrote for you: list, show, cat, pin, and apply snapshot retention",
			"shepherd artifact list [--lane ID] [--state S] [--json] | show <id> [--json] | pin <id> | unpin <id> | gc [--keep-days N] [--cap-mb N] [--dry-run]", runArtifact},
		{"agents", "Agent CLIs: their sign-ins on the daemon, sign one in or out, set one up", "shepherd agents [list] [--json] | login claude [--scope user|tenant] | logout claude [--scope user|tenant] | setup cursor", runAgents},
		{"worker", "On a controller: enrol the machines that link in (add, list, revoke, remove, confirm a changed id)",
			"shepherd worker add <name> | list [--json] | revoke <name> | remove <name> | confirm <name>", runWorkerCmd},
		{"mcp", "Serve Shepherd's operator tools over MCP on stdio, for Claude Code and other agents",
			"shepherd mcp   (register: claude mcp add --scope user shepherd -- shepherd mcp)", runMCP},
		{"status", "Show the daemon, its workspaces, and where you are", "shepherd status [--json]", runStatus},
		{"feed", "Show the daemon's feed: what happened recently, and with --follow what happens next",
			"shepherd feed [--limit N] [--follow] [--json]", runFeed},
		{"where", "Show the workspace, repo and lane for a directory", "shepherd where [dir] [--json]", runWhere},
		{"host", "List the machines this one can reach, and check that one answers",
			"shepherd host list | check [NAME]", runHost},
		{"login", "Log in to a hosted daemon, keeping this machine's device token in its home",
			"shepherd login [URL] [--user NAME] [--name NAME] [--password-stdin]", runLogin},
		{"cluster", "Link this daemon to a controller, and see what a controller or worker is: workers, links and their state",
			"shepherd cluster status [--json] | route <repo|origin> [--lane L] [--agent A] [--json] | join <https URL> <code>", runCluster},
		// member is the old name of worker's machine subcommands, hidden, for one release.
		{"member", "", "shepherd worker add <name> | list [--json] | revoke <name> | remove <name> | confirm <name>", runMember},
		{"logout", "Log out of a hosted daemon, revoking this machine's token and forgetting it here",
			"shepherd logout [URL]", runLogout},
		{"account", "Set a hosted daemon's owner password and second factor, on the daemon's own machine",
			"shepherd account set [--password-stdin] | sign-out-all", runAccount},
		{"user", "Add, list and remove a hosted daemon's users, set their passwords and roles, or sign them out, on the daemon's own machine",
			"shepherd user add <name> [--role R] [--tenant T] [--password-stdin] | list [--json] | role <name> <tenant> <role|none> | set-password <name> [--password-stdin] | signout <name> | remove <name>", runUser},
		{"tenant", "List the tenants you are in, or, as an owner of the default tenant, add, rename and remove them",
			"shepherd tenant list [--json] | add <slug> [--name N] [--owner USER] | rename <slug> --name N | remove <slug> [--force]", runTenant},
		{"settings", "The tenant's own settings in the store: show them with where each came from, or import them once from a config.yaml",
			"shepherd settings show [--json] | import <config.yaml> [--dry-run] [--confirm] [--json]", runSettings},
		{"version", "Print the version", "shepherd version", runVersion},
	}
}

// Main runs the shepherd command and returns its exit code.
func Main(args []string) int {
	home, err := paths.Home()
	if err != nil {
		fmt.Fprintln(os.Stderr, "shepherd:", err)
		return 1
	}
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "shepherd:", err)
		return 1
	}
	env := Env{
		Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
		Interactive: term.IsTerminal(int(os.Stdin.Fd())),
		Layout:      paths.Layout{Home: home}, Cwd: cwd,
		Autostart: os.Getenv(NoAutostartEnv) == "",
		Client:    "cli",
	}
	if exe, err := os.Executable(); err == nil {
		env.Exe = exe
	}
	ctx, stop := notifyContext(context.Background(), args)
	defer stop()
	return Run(ctx, env, args)
}

// notifyContext ends ctx on the signals that end the command line args. A closed
// terminal (SIGHUP) ends a command the way Ctrl-C does, so that Run's deferred cleanup
// closes any ssh tunnel instead of leaving it behind. The daemon is the exception:
// SIGHUP asks it to reload its config (see daemon.Server.ReloadConfig), never to stop.
func notifyContext(parent context.Context, args []string) (context.Context, context.CancelFunc) {
	sigs := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !isDaemonRun(args) {
		sigs = append(sigs, syscall.SIGHUP)
	}
	return signal.NotifyContext(parent, sigs...)
}

// Run dispatches args to a command.
func Run(ctx context.Context, env Env, args []string) int {
	if !env.selected {
		g, rest, err := splitGlobals(args)
		if err == nil {
			env.Remote, err = selectHost(env, g)
		}
		if err != nil {
			fmt.Fprintln(env.Stderr, "shepherd:", err)
			return 2
		}
		args, env.selected, env.Tenant = rest, true, g.tenant
		if g.worker != "" {
			env.Worker, env.workerScope, env.Cwd = g.worker, [2]string{g.workspace, g.repo}, client.RemoteCwd
			env.actKey = actKey(g)
			env.retry = retryCommand(env.actKey, args)
		}
		if env.Remote != nil {
			// Whatever ends this call, a panic included, ends the tunnel with it.
			defer env.Remote.Close()
			env.Cwd = client.RemoteCwd
		}
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		usage(env.Stdout)
		return 0
	}
	for _, c := range commands() {
		if c.name != args[0] {
			continue
		}
		if env.Remote != nil {
			if why := remoteRefusal(env.Remote, c.name, args[1:]); why != "" {
				fmt.Fprintln(env.Stderr, "shepherd:", why)
				return 2
			}
		}
		err := c.run(ctx, env, args[1:])
		switch {
		case err == nil:
			return 0
		case errors.Is(err, flag.ErrHelp):
			fmt.Fprintln(env.Stdout, "usage:", c.usage)
			return 0
		case errors.Is(err, errHeld):
			return ExitHeld
		case errors.Is(err, errSilent):
			return 1
		case errors.Is(err, errUsage):
			fmt.Fprintln(env.Stderr, "usage:", c.usage)
			return 2
		default:
			msg := err.Error()
			if env.Remote != nil {
				msg = remoteHint(err)
			}
			fmt.Fprintln(env.Stderr, "shepherd:", msg)
			return 1
		}
	}
	fmt.Fprintf(env.Stderr, "shepherd: unknown command %q\n\n", args[0])
	usage(env.Stderr)
	return 2
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "shepherd: one voice to direct a swarm of AI agents")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Commands:")
	cs := commands()
	sort.Slice(cs, func(i, j int) bool { return cs[i].name < cs[j].name })
	for _, c := range cs {
		if c.summary == "" {
			continue // internal: used by agents, not people
		}
		fmt.Fprintf(w, "  %-9s %s\n", c.name, c.summary)
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "Files live in ~/.shepherd, or $%s if set.\n", paths.HomeEnv)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "To act on a daemon on another machine, over ssh, put these before the command:")
	fmt.Fprintf(w, "  --host NAME|ssh://[user@]host[:port]  (or $%s; NAME is in ~/.shepherd/hosts.yaml)\n", remote.HostEnv)
	fmt.Fprintf(w, "  --workspace NAME  --repo NAME         what a current directory would pick (or $%s, $%s)\n", WorkspaceEnv, RepoEnv)
	fmt.Fprintln(w, "  --local                               ignore a default host")
	fmt.Fprintln(w, "  --tenant SLUG                         the tenant to act in, for a user in several")
	fmt.Fprintln(w, "  --worker NAME                         on a controller: read and act on that worker's lanes and runs")
	fmt.Fprintf(w, "  --idempotency-key K                   with --worker: name its actions, to retry them at most once (or $%s)\n", IdempotencyKeyEnv)
}

// flags returns a FlagSet that reports errors instead of exiting, and parses
// interspersed flags and positional arguments (shepherd where ~/git --json).
func flags(name string, env Env) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	return fs
}

func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, err
			}
			return nil, errUsage
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

// NoAutostartEnv, when set, stops commands from starting a daemon (for scripts and CI,
// where a daemon left running would be a surprise).
const NoAutostartEnv = "SHEPHERD_NO_AUTOSTART"

// dial returns a client for a running daemon, starting one first if none answers and
// autostart is allowed.
func dial(ctx context.Context, env Env) (*client.Client, error) {
	c, err := dialAny(ctx, env)
	if c != nil {
		c.Tenant = env.Tenant
		if env.Worker != "" {
			c.Worker, c.ActKey, c.RetryHint = env.Worker, env.actKey, env.retry
			if env.Remote == nil {
				c.SetScope(env.workerScope[0], env.workerScope[1])
			}
		}
	}
	return c, err
}

func dialAny(ctx context.Context, env Env) (*client.Client, error) {
	if env.Remote != nil {
		// Never start a daemon on someone else's machine: the person does that there.
		return env.Remote.client(ctx, env.Client)
	}
	if c, err := connect(ctx, env); err == nil {
		return c, nil
	}
	if !env.Autostart || env.Exe == "" {
		return nil, client.ErrNoDaemon
	}
	return startDaemon(ctx, env, true)
}

// connect returns a client for the daemon in the runtime file, if it answers.
func connect(ctx context.Context, env Env) (*client.Client, error) {
	c, err := client.FromRuntime(env.Layout.Runtime())
	if err != nil {
		return nil, err
	}
	c.Name = env.Client
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, err := c.Status(probe); err != nil {
		return nil, err
	}
	return c, nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func joinOr(s []string, empty string) string {
	if len(s) == 0 {
		return empty
	}
	return strings.Join(s, ", ")
}
