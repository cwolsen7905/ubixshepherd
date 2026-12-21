package cli

import (
	"strings"
	"testing"
)

// group list and group brief read the groups and a brief; their tools run them.
func TestGroupCLIAndTools(t *testing.T) {
	h := newHarness(t, "", false)
	if code := h.run("group", "list"); code != 0 {
		t.Fatalf("group list: %d %s", code, h.err)
	}
	if code := h.run("group", "brief"); code != 2 {
		t.Fatalf("brief with no group: %d", code)
	}
	if code := h.run("group", "brief", "nope"); code == 0 {
		t.Fatalf("an unknown group's brief: %s", h.out)
	}
	want := map[string]string{"group_list": "group list", "group_brief": "group brief docs"}
	for _, tl := range mcpTools() {
		w, ok := want[tl.Name]
		if !ok {
			continue
		}
		args, err := tl.args(map[string]any{"group": "docs"})
		if err != nil || strings.Join(args, " ") != w {
			t.Errorf("%s: %v %v", tl.Name, args, err)
		}
		delete(want, tl.Name)
	}
	if len(want) != 0 {
		t.Fatalf("missing tools: %v", want)
	}
}
