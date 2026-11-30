package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/store"
	"unicode/utf8"
)

func mcpExchange(t *testing.T, env Env, lines ...string) []map[string]any {
	t.Helper()
	var out bytes.Buffer
	if err := serveMCP(context.Background(), env, strings.NewReader(strings.Join(lines, "\n")+"\n"), &out, mcpTools(), mcpInstructions, 0); err != nil {
		t.Fatal(err)
	}
	var resps []map[string]any
	dec := json.NewDecoder(&out)
	for dec.More() {
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			t.Fatal(err)
		}
		resps = append(resps, m)
	}
	return resps
}

func toolText(t *testing.T, resp map[string]any) (string, bool) {
	t.Helper()
	res, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result: %v", resp)
	}
	content := res["content"].([]any)[0].(map[string]any)
	return content["text"].(string), res["isError"].(bool)
}

func TestMCPHandshakeAndList(t *testing.T) {
	h := newHarness(t, "", false)
	resps := mcpExchange(t, h.env,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"nope"}`,
		`not json`,
	)
	if len(resps) != 4 {
		t.Fatalf("got %d responses: %v", len(resps), resps)
	}
	init := resps[0]["result"].(map[string]any)
	if init["protocolVersion"] != "2025-06-18" || init["instructions"] == "" {
		t.Errorf("initialize = %v", init)
	}
	tools := resps[1]["result"].(map[string]any)["tools"].([]any)
	names := map[string]bool{}
	for _, tl := range tools {
		names[tl.(map[string]any)["name"].(string)] = true
	}
	for _, n := range []string{"shepherd_status", "lane_open", "lane_close", "lane_widen", "lane_narrow", "lane_ship", "lane_list", "fold_gc", "shepherd_where", "workspace_rename", "feed_recent"} {
		if !names[n] {
			t.Errorf("tool %s missing", n)
		}
	}
	if resps[2]["error"].(map[string]any)["code"].(float64) != -32601 {
		t.Errorf("unknown method: %v", resps[2])
	}
	if resps[3]["error"].(map[string]any)["code"].(float64) != -32700 {
		t.Errorf("parse error: %v", resps[3])
	}
}

// feed_recent runs shepherd feed: the newest 20 items by default, or limit of them.
func TestMCPFeedRecent(t *testing.T) {
	h := newHarness(t, "", false)
	for i := 1; i <= 25; i++ {
		if err := h.srv.Store.AddFeed(context.Background(), store.FeedCommit, fmt.Sprintf("commit number %d", i), 0); err != nil {
			t.Fatal(err)
		}
	}
	resps := mcpExchange(t, h.env,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"feed_recent","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"feed_recent","arguments":{"limit":2}}}`,
	)
	text, isErr := toolText(t, resps[0])
	if isErr || strings.Count(text, "commit number") != 20 || strings.Contains(text, "commit number 5\n") || !strings.Contains(text, "commit number 25") {
		t.Errorf("feed_recent without limit: %v %s", isErr, text)
	}
	text, isErr = toolText(t, resps[1])
	if isErr || strings.Count(text, "commit number") != 2 || !strings.Contains(text, "commit number 24") || !strings.Contains(text, "commit number 25") {
		t.Errorf("feed_recent limit 2: %v %s", isErr, text)
	}
}

func TestMCPLaneTools(t *testing.T) {
	h := newHarness(t, "", false)
	root, _ := laneWorkspace(t)
	if code := h.run("init", root, "--yes"); code != 0 {
		t.Fatalf("init: %s", h.err)
	}
	h.env.Cwd = root
	resps := mcpExchange(t, h.env,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"lane_open","arguments":{"repo":"app","name":"feat/mcp","scope":["src/**"]}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"lane_open","arguments":{"repo":"app","name":"feat/other","scope":["src/x/**"]}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"lane_list","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"lane_open","arguments":{"repo":"app","name":"bad","scope":"src/**"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"lane_ship","arguments":{"repo":"app","name":"feat/mcp"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"lane_close","arguments":{"repo":"app","name":"feat/mcp"}}}`,
	)
	text, isErr := toolText(t, resps[0])
	if isErr || !strings.Contains(text, filepath.Join("app-worktrees", "feat-mcp")) {
		t.Errorf("lane_open: %v %s", isErr, text)
	}
	text, isErr = toolText(t, resps[1])
	if !isErr || !strings.Contains(text, "overlaps lane feat/mcp") {
		t.Errorf("overlapping lane_open: %v %s", isErr, text)
	}
	text, _ = toolText(t, resps[2])
	if !strings.Contains(text, "feat/mcp") {
		t.Errorf("lane_list: %s", text)
	}
	if _, isErr = toolText(t, resps[3]); !isErr {
		t.Error("scope as a string accepted")
	}
	// app has not opted in to Shepherd pushing: lane_ship refuses and says why.
	text, isErr = toolText(t, resps[4])
	if !isErr || !strings.Contains(text, "app has not opted in to Shepherd pushing") || !strings.Contains(text, "push lane feat/mcp yourself") {
		t.Errorf("lane_ship: %v %s", isErr, text)
	}
	text, isErr = toolText(t, resps[5])
	if isErr || !strings.Contains(text, "closed lane feat/mcp") {
		t.Errorf("lane_close: %v %s", isErr, text)
	}
}

func TestMCPLaneNarrow(t *testing.T) {
	h := newHarness(t, "", false)
	root, _ := laneWorkspace(t)
	if code := h.run("init", root, "--yes"); code != 0 {
		t.Fatalf("init: %s", h.err)
	}
	h.env.Cwd = root
	call := func(id int, name, args string) string {
		return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, id, name, args)
	}
	resps := mcpExchange(t, h.env,
		call(1, "lane_open", `{"repo":"app","name":"feat/big","scope":["src/**","docs/*.md"]}`),
		call(2, "lane_open", `{"repo":"app","name":"feat/small","scope":["src/b/**"]}`),
		call(3, "lane_narrow", `{"repo":"app","name":"feat/big","to":["src/a/**"]}`),
		call(4, "lane_narrow", `{"repo":"app","name":"feat/big","to":["cmd/**"]}`),
		call(5, "lane_narrow", `{"repo":"app","name":"feat/big","drop":["src/**"],"to":["src/a/**"]}`),
		call(6, "lane_open", `{"repo":"app","name":"feat/small","scope":["src/b/**"]}`),
		call(7, "lane_narrow", `{"repo":"app","name":"feat/big","drop":["nope/**"]}`),
		call(8, "lane_narrow", `{"repo":"app","name":"feat/big","drop":["src/a/**","docs/*.md"]}`),
		call(9, "lane_narrow", `{"repo":"app","name":"feat/big"}`),
	)
	if text, isErr := toolText(t, resps[0]); isErr {
		t.Fatalf("open big: %s", text)
	}
	if text, isErr := toolText(t, resps[1]); !isErr || !strings.Contains(text, "overlaps lane feat/big") {
		t.Errorf("small before narrowing: %v %s", isErr, text)
	}
	// Adding a subset while keeping src/** changes nothing: src/a/** is already held.
	if text, isErr := toolText(t, resps[2]); isErr {
		t.Errorf("subset kept beside its parent: %s", text)
	}
	if text, isErr := toolText(t, resps[3]); !isErr || !strings.Contains(text, "only shrinks") {
		t.Errorf("widening narrow: %v %s", isErr, text)
	}
	if text, isErr := toolText(t, resps[4]); isErr || !strings.Contains(text, "src/a/**") || strings.Contains(text, "src/**,") {
		t.Errorf("narrow: %v %s", isErr, text)
	}
	if text, isErr := toolText(t, resps[5]); isErr {
		t.Errorf("a freed path should be open to another lane at once: %s", text)
	}
	if text, isErr := toolText(t, resps[6]); !isErr || !strings.Contains(text, "not in the lane's scope") {
		t.Errorf("drop a glob not held: %v %s", isErr, text)
	}
	if text, isErr := toolText(t, resps[7]); !isErr || !strings.Contains(text, "needs a scope") {
		t.Errorf("drop everything: %v %s", isErr, text)
	}
	if _, isErr := toolText(t, resps[8]); !isErr {
		t.Error("narrow with nothing to do accepted")
	}
}

func TestLaneOpenWarnsAboutApprovedItemButNotItsOwn(t *testing.T) {
	h := newHarness(t, "", false)
	root, app := laneWorkspace(t)
	if code := h.run("init", root, "--yes"); code != 0 {
		t.Fatalf("init: %s", h.err)
	}
	h.env.Cwd = root
	for plan, body := range map[string]string{"plans/own.md": "Scope: src/own/**\n", "plans/other.md": "Scope: docs/**\n"} {
		if err := os.MkdirAll(filepath.Join(app, "plans"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(app, plan), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range [][]string{{"add", "plans"}, {"commit", "-q", "-m", "plans"}, {"push", "-q", "origin", "HEAD:main"}} {
		cmd := exec.Command("git", append([]string{"-C", app}, a...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@e", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@e")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", a, err, out)
		}
	}
	for _, a := range [][]string{
		{"next", "add", "own work", "--repo", "app", "--plan", "plans/own.md", "--approved"},
		{"next", "add", "other work", "--repo", "app", "--plan", "plans/other.md", "--approved"},
	} {
		if code := h.run(a...); code != 0 {
			t.Fatalf("%v: %s", a, h.err)
		}
	}
	resps := mcpExchange(t, h.env,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"lane_open","arguments":{"repo":"app","name":"feat/own","scope":["src/own/**"],"item":1}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"lane_open","arguments":{"repo":"app","name":"feat/doc","scope":["docs/x/**"]}}}`,
	)
	text, isErr := toolText(t, resps[0])
	if isErr || strings.Contains(text, "warning") {
		t.Errorf("a lane opened for its own item warned about it: %v %s", isErr, text)
	}
	text, isErr = toolText(t, resps[1])
	if isErr || !strings.Contains(text, "warning") || !strings.Contains(text, "other work") || !strings.Contains(text, "docs/x/**") {
		t.Errorf("an overlapping open should succeed with a warning: %v %s", isErr, text)
	}
}

func TestCapOutput(t *testing.T) {
	if got := capOutput("short", 500, "x"); got != "short" {
		t.Errorf("short output changed: %q", got)
	}
	long := "START " + strings.Repeat("é middle ", 2000) + " END"
	got := capOutput(long, 1000, "Read the log file.")
	if n := len([]rune(got)); n > 1000 {
		t.Errorf("capped to %d characters, want at most 1000", n)
	}
	if !strings.HasPrefix(got, "START ") || !strings.HasSuffix(got, " END") ||
		!strings.Contains(got, "characters cut: the front desk sees at most 1000") || !strings.Contains(got, "Read the log file.") {
		t.Errorf("capped = %q", got)
	}
	if !utf8.ValidString(got) {
		t.Error("a character was split")
	}
}

// The desk's server caps what a tool returns and says how to read more; a server with
// no cap of its own (an external client's) returns it whole.
func TestMCPMaxOutput(t *testing.T) {
	h := newHarness(t, "", false)
	help := mcpTool{Name: "help", InputSchema: obj(map[string]any{}), more: "Ask for less.",
		args: func(map[string]any) ([]string, error) { return []string{"help"}, nil }}
	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"help","arguments":{}}}` + "\n"
	serve := func(max int) string {
		var out bytes.Buffer
		if err := serveMCP(context.Background(), h.env, strings.NewReader(call), &out, []mcpTool{help}, "", max); err != nil {
			t.Fatal(err)
		}
		var resp map[string]any
		json.Unmarshal(out.Bytes(), &resp)
		text, _ := toolText(t, resp)
		return text
	}
	whole := serve(0)
	if len(whole) < 1000 || strings.Contains(whole, "characters cut") {
		t.Fatalf("uncapped = %d characters: %q", len(whole), whole)
	}
	capped := serve(config.MinToolOutputChars)
	if len([]rune(capped)) > config.MinToolOutputChars || !strings.Contains(capped, "Ask for less.") || !strings.HasPrefix(capped, whole[:50]) ||
		!strings.HasSuffix(capped, whole[len(whole)-50:]) {
		t.Errorf("capped = %q", capped)
	}
}

func TestMCPWorkspaceRename(t *testing.T) {
	h := newHarness(t, "", false)
	root := makeWorkspace(t)
	if code := h.run("init", root, "--yes", "--name", "alpha"); code != 0 {
		t.Fatalf("init: %s", h.err)
	}
	resps := mcpExchange(t, h.env,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"workspace_rename","arguments":{"workspace":"alpha","name":"beta"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"workspace_rename","arguments":{"workspace":"alpha","name":"gamma"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"workspace_rename","arguments":{"workspace":"beta","name":""}}}`,
	)
	if text, isErr := toolText(t, resps[0]); isErr || !strings.Contains(text, "Renamed workspace alpha to beta") {
		t.Errorf("workspace_rename: %v %s", isErr, text)
	}
	if text, isErr := toolText(t, resps[1]); !isErr || !strings.Contains(text, `no workspace "alpha"`) {
		t.Errorf("old name after rename: %v %s", isErr, text)
	}
	if text, isErr := toolText(t, resps[2]); !isErr || !strings.Contains(text, "non-empty") {
		t.Errorf("empty name: %v %s", isErr, text)
	}
}

// TestMCPAgentEnumsMatchConfig fails when a tool's agent enum drifts from config.Agents.
func TestMCPAgentEnumsMatchConfig(t *testing.T) {
	found := 0
	for _, tool := range append(mcpTools(), workerTools()...) {
		props, _ := tool.InputSchema["properties"].(map[string]any)
		agent, ok := props["agent"].(map[string]any)
		if !ok {
			continue
		}
		enum, ok := agent["enum"].([]string)
		if !ok {
			continue
		}
		found++
		if !slices.Equal(enum, config.Agents) {
			t.Errorf("%s: agent enum %v differs from config.Agents %v", tool.Name, enum, config.Agents)
		}
	}
	if found == 0 {
		t.Fatal("no agent enums found")
	}
}
