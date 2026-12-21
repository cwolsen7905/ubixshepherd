package desk

import "testing"

func TestNeedsYouAskDoesNotDropStorageNamesAsWaitingIDs(t *testing.T) {
	reply := "Needs you:\n- Should we move the artifacts to S3?\n- Use B2 or R2 for storage?\n- Is F1 the right target?"
	want := "1. Should we move the artifacts to S3?\n2. Use B2 or R2 for storage?\n3. Is F1 the right target?"
	if got := NeedsYouAsk(reply); got != want {
		t.Errorf("NeedsYouAsk() = %q, want %q", got, want)
	}
}

func TestNeedsYouAskDropsLeadingWaitingIDs(t *testing.T) {
	reply := "Needs you:\n- D410 choose one of the listed options\n- Should we move the artifacts to S3?"
	want := "Should we move the artifacts to S3?"
	if got := NeedsYouAsk(reply); got != want {
		t.Errorf("NeedsYouAsk() = %q, want %q", got, want)
	}
}
