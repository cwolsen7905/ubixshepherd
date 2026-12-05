// Package agentauth keeps the sign-ins Shepherd gives agent CLIs, for a daemon whose
// agent CLIs nobody can log in to by hand (a hosted controller in a container).
//
// A person pastes a credential the CLI accepts in its environment (for Claude Code, an
// API key or a long-lived token from `claude setup-token`). The daemon keeps it in a file
// in its home, mode 0600, never in the store and never in a log, and adds the value to
// what redact masks. It is kept for one user of one tenant, or for the whole tenant, and
// handed only to that agent CLI's process, for work of that tenant: the user's own when
// the work is theirs, else the tenant's. Shepherd never gives it to another tenant's work
// or shows it through its routes. It is not a boundary against an agent process: agents
// of every tenant run as the daemon's OS user, which can read the daemon's home.
//
// The table of agents is general; only Claude Code is in it today.
package agentauth

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/redact"
)

// Kinds of credential.
const (
	// KindAPIKey is a provider API key, billed to the API account.
	KindAPIKey = "api_key"
	// KindOAuthToken is a long-lived token from the CLI's own login (a subscription).
	KindOAuthToken = "oauth_token"
)

// Scopes a sign-in is kept for.
const (
	ScopeUser   = "user"
	ScopeTenant = "tenant"
)

// Agent says how one agent CLI takes a sign-in.
type Agent struct {
	// Name is the adapter's name (dispatch); Label is how the person knows it.
	Name, Label string
	// Vars maps each kind it takes to the environment variable that carries it.
	Vars map[string]string
	// Detect names the kind of a pasted value, or says why it is not one.
	Detect func(value string) (string, error)
	// SignedOut says a line of the CLI's output says it is not signed in.
	SignedOut func(line string) bool
	// KindText is each kind in words, for the person.
	KindText map[string]string
	// Unset are the variables the CLI reads a credential from: a process given one drops
	// the others the daemon's own environment may hold, so the one given wins.
	Unset []string
}

var agents = map[string]Agent{
	"claude": {
		Name: "claude", Label: "Claude",
		Vars:      map[string]string{KindAPIKey: "ANTHROPIC_API_KEY", KindOAuthToken: "CLAUDE_CODE_OAUTH_TOKEN"},
		Detect:    claudeKind,
		SignedOut: claudeSignedOut,
		KindText:  map[string]string{KindAPIKey: "API key", KindOAuthToken: "token from claude setup-token"},
		Unset:     []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_AUTH_TOKEN"},
	},
}

// For returns the named agent, and whether Shepherd can sign it in.
func For(name string) (Agent, bool) {
	a, ok := agents[name]
	return a, ok
}

// Names lists the agents Shepherd can sign in, sorted.
func Names() []string {
	out := make([]string, 0, len(agents))
	for n := range agents {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Unknown is the refusal for an agent not in the table.
func Unknown(name string) error {
	return fmt.Errorf("Shepherd cannot sign in %q: it signs in %s", name, strings.Join(Names(), ", "))
}

// claudeKind tells an API key (sk-ant-api...) from a setup-token token (sk-ant-oat...).
func claudeKind(v string) (string, error) {
	switch {
	case strings.HasPrefix(v, "sk-ant-oat"):
		return KindOAuthToken, nil
	case strings.HasPrefix(v, "sk-ant-api"):
		return KindAPIKey, nil
	}
	return "", errors.New("that is not an Anthropic API key (sk-ant-api...) or a token from claude setup-token (sk-ant-oat...)")
}

var claudeSignedOutWords = regexp.MustCompile(`(?i)not logged in|please run /login|invalid api key|oauth token (has expired|has been revoked|is invalid)`)

// claudeSignedOut reads Claude Code's output: an assistant message it made up for a
// failed login (error authentication_failed), a failed result in those words, or the
// words alone on a line that is not JSON (its standard error). A line of the agent's own
// work (a tool's output, its reply) is never read for the words.
func claudeSignedOut(line string) bool {
	line = strings.TrimSpace(line)
	if line == "" {
		return false
	}
	if !strings.HasPrefix(line, "{") {
		return claudeSignedOutWords.MatchString(line)
	}
	var m struct {
		Type    string `json:"type"`
		Error   string `json:"error"`
		IsError bool   `json:"is_error"`
		Result  string `json:"result"`
	}
	if json.Unmarshal([]byte(line), &m) != nil {
		return false
	}
	switch m.Type {
	case "assistant":
		return m.Error == "authentication_failed"
	case "result":
		return m.IsError && claudeSignedOutWords.MatchString(m.Result)
	}
	return false
}

// Value checks a pasted credential for the agent and returns it trimmed, with its kind.
func (a Agent) Value(raw string) (value, kind string, err error) {
	value = strings.TrimSpace(raw)
	switch {
	case value == "":
		return "", "", errors.New("paste the key or token: it is empty")
	case strings.ContainsAny(value, " \t\r\n"):
		return "", "", errors.New("that has spaces or line breaks inside it: paste the key or token alone")
	case len(value) < 20 || len(value) > 2048:
		return "", "", errors.New("that is too short or too long to be a key or token")
	}
	kind, err = a.Detect(value)
	return value, kind, err
}

// SignInText is the plain line a turn or run that failed for want of a sign-in shows.
func SignInText(agent, machine string) string {
	label := agent
	if a, ok := For(agent); ok {
		label = a.Label
	}
	return fmt.Sprintf("%s isn't signed in on %s. Sign it in from Settings, or with shepherd agents login %s.", label, machine, agent)
}

// Machine is the name SignInText uses for this machine.
func Machine() string {
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	return "this machine"
}

// Info is what is known of a kept sign-in, never its value.
type Info struct {
	Kind string    `json:"kind"`
	Set  time.Time `json:"set"`
}

// Keeper keeps the sign-ins under Dir, one file per agent and scope:
// Dir/t<tenant>/<agent>.json for a tenant's, Dir/t<tenant>/u<user>/<agent>.json for a
// user's. Directories are 0700, files 0600.
type Keeper struct {
	Dir string
	mu  sync.Mutex
}

type record struct {
	Kind  string    `json:"kind"`
	Value string    `json:"value"`
	Set   time.Time `json:"set"`
}

// path is the file of the agent's sign-in for the tenant, or the tenant's user when user
// is not 0. The agent is one of the table's, so its name is safe in a path.
func (k *Keeper) path(agent string, tenant, user int64) (string, error) {
	if _, ok := agents[agent]; !ok {
		return "", Unknown(agent)
	}
	if tenant <= 0 || user < 0 {
		return "", errors.New("a sign-in is kept for a tenant")
	}
	dir := filepath.Join(k.Dir, fmt.Sprintf("t%d", tenant))
	if user > 0 {
		dir = filepath.Join(dir, fmt.Sprintf("u%d", user))
	}
	return filepath.Join(dir, agent+".json"), nil
}

// Put keeps the value for the agent, for the tenant's user (or the tenant, user 0),
// replacing any kept before. The value is checked first (Agent.Value).
func (k *Keeper) Put(agent, raw string, tenant, user int64, now time.Time) (Info, error) {
	a, ok := For(agent)
	if !ok {
		return Info{}, Unknown(agent)
	}
	value, kind, err := a.Value(raw)
	if err != nil {
		return Info{}, err
	}
	p, err := k.path(agent, tenant, user)
	if err != nil {
		return Info{}, err
	}
	redact.Secret(value)
	rec := record{Kind: kind, Value: value, Set: now.UTC().Truncate(time.Second)}
	b, err := json.Marshal(rec)
	if err != nil {
		return Info{}, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return Info{}, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), "."+agent+"-*")
	if err != nil {
		return Info{}, err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return Info{}, err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return Info{}, err
	}
	if err := tmp.Close(); err != nil {
		return Info{}, err
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		return Info{}, err
	}
	return Info{Kind: rec.Kind, Set: rec.Set}, nil
}

// read reads one scope's record; ok is false when there is none.
func (k *Keeper) read(agent string, tenant, user int64) (record, bool, error) {
	p, err := k.path(agent, tenant, user)
	if err != nil {
		return record{}, false, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return record{}, false, nil
	}
	if err != nil {
		return record{}, false, err
	}
	var rec record
	if err := json.Unmarshal(b, &rec); err != nil || rec.Value == "" {
		return record{}, false, fmt.Errorf("the kept sign-in for %s is unreadable; sign in again", agent)
	}
	redact.Secret(rec.Value)
	return rec, true, nil
}

// Info is what is kept for exactly this scope (the tenant's user, or the tenant for user
// 0), or nil.
func (k *Keeper) Info(agent string, tenant, user int64) (*Info, error) {
	rec, ok, err := k.read(agent, tenant, user)
	if err != nil || !ok {
		return nil, err
	}
	return &Info{Kind: rec.Kind, Set: rec.Set}, nil
}

// Remove forgets this scope's sign-in, and says whether there was one.
func (k *Keeper) Remove(agent string, tenant, user int64) (bool, error) {
	p, err := k.path(agent, tenant, user)
	if err != nil {
		return false, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	err = os.Remove(p)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Env is what the agent's process gets for work of the tenant done for user (0 for work
// Shepherd does on its own): the user's sign-in, else the tenant's. set is KEY=VALUE for
// the process alone; unset names the variables it must not inherit from the daemon, so
// the sign-in given wins. Both are empty when nothing is kept, and the process then signs
// in as it would without Shepherd.
func (k *Keeper) Env(agent string, tenant, user int64) (set, unset []string, err error) {
	if k == nil || tenant <= 0 {
		return nil, nil, nil
	}
	a, ok := For(agent)
	if !ok {
		return nil, nil, nil
	}
	rec, found := record{}, false
	if user > 0 {
		if rec, found, err = k.read(agent, tenant, user); err != nil {
			return nil, nil, err
		}
	}
	if !found {
		if rec, found, err = k.read(agent, tenant, 0); err != nil || !found {
			return nil, nil, err
		}
	}
	name, ok := a.Vars[rec.Kind]
	if !ok {
		return nil, nil, fmt.Errorf("the kept sign-in for %s has an unknown kind %q; sign in again", agent, rec.Kind)
	}
	return []string{name + "=" + rec.Value}, append([]string(nil), a.Unset...), nil
}
