package desk

import (
	"strings"
	"testing"
)

// A desk on a controller is told its repos live on workers; one on its own is not, and a
// resumed session is told nothing again.
func TestControllerBriefOnlyOnAController(t *testing.T) {
	brief := func(s Spec) string {
		a := Claude{Shepherd: "shepherd"}.Args(s)
		for i, v := range a {
			if v == "--append-system-prompt" {
				return a[i+1]
			}
		}
		return ""
	}
	on := brief(Spec{Session: "s", New: true, Controller: true})
	if !strings.Contains(on, ControllerBrief) || !strings.Contains(on, "never suggest adding a repo to this workspace") {
		t.Fatalf("a controller's desk has no controller paragraph:\n%s", on)
	}
	if off := brief(Spec{Session: "s", New: true}); strings.Contains(off, "This Shepherd is a controller") {
		t.Fatal("a desk on its own was told it is a controller")
	}
	if !strings.Contains(on, ReadingBrief) || !strings.Contains(brief(Spec{Session: "s", New: true}), ReadingBrief) {
		t.Fatal("a desk was not told to read lean")
	}
	if !strings.Contains(on, ScopeBrief) || !strings.Contains(brief(Spec{Session: "s", New: true}), ScopeBrief) {
		t.Fatal("a desk was not told to scope lanes from the files the work names")
	}
	if strings.ContainsRune(ControllerBrief+ReadingBrief+ScopeBrief, '\u2014') {
		t.Fatal("the controller paragraph has an em dash")
	}
}
