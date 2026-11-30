package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/paths"
)

func shortStartingLimit(t *testing.T, d time.Duration) {
	t.Helper()
	oldLimit, oldNote := startingLimit, startingNote
	t.Cleanup(func() { startingLimit, startingNote = oldLimit, oldNote })
	startingLimit, startingNote = d, time.Hour
}

// A daemon that says it is migrating its store is waited for past the usual limit, and the
// wait says why; it is not reported as a start that failed until startingLimit.
func TestWaitForDaemonWaitsForAStartingDaemon(t *testing.T) {
	shortStartingLimit(t, 600*time.Millisecond)
	l := paths.Layout{Home: t.TempDir()}
	if err := writeStarting(l, "migrating the store (step 2 of 3)", time.Now()); err != nil {
		t.Fatal(err)
	}
	errOut := &bytes.Buffer{}
	env := Env{Stdout: io.Discard, Stderr: errOut, Layout: l}
	t0 := time.Now()
	if _, err := waitForDaemon(context.Background(), env, 50*time.Millisecond); err == nil {
		t.Fatal("no daemon answered, yet the wait succeeded")
	}
	if d := time.Since(t0); d < 500*time.Millisecond {
		t.Errorf("gave up after %s, before the starting limit", d)
	}
	if !strings.Contains(errOut.String(), "still starting") || !strings.Contains(errOut.String(), "migrating the store (step 2 of 3)") {
		t.Errorf("the wait did not say what it waits for: %q", errOut)
	}
	clearStarting(l)
	if _, err := os.Stat(l.Starting()); !os.IsNotExist(err) {
		t.Errorf("clearStarting left the file: %v", err)
	}
}

// Without a starting daemon, or with one whose process has ended, the wait ends at its limit.
func TestWaitForDaemonDoesNotWaitForAnEndedStart(t *testing.T) {
	shortStartingLimit(t, 10*time.Second)
	l := paths.Layout{Home: t.TempDir()}
	env := Env{Stdout: io.Discard, Stderr: io.Discard, Layout: l}
	t0 := time.Now()
	if _, err := waitForDaemon(context.Background(), env, 50*time.Millisecond); err == nil {
		t.Fatal("no daemon answered, yet the wait succeeded")
	}
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Skip("no true command")
	}
	if err := os.WriteFile(l.Starting(), []byte(`{"pid":`+strconv.Itoa(cmd.Process.Pid)+`,"phase":"migrating the store"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := waitForDaemon(context.Background(), env, 50*time.Millisecond); err == nil {
		t.Fatal("no daemon answered, yet the wait succeeded")
	}
	if d := time.Since(t0); d > 5*time.Second {
		t.Errorf("waited %s for a daemon that is not starting", d)
	}
}
