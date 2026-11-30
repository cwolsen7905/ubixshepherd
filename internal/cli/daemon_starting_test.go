package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/paths"
)

// A marker left by a daemon that died without cleaning up (a SIGKILL) stops being waited
// for once it has not been refreshed for startingStale, even when its pid is alive again
// (reused), and so does one older than startingLimit or with no heartbeat.
func TestStaleStartingMarkerIsNotWaitedFor(t *testing.T) {
	l := paths.Layout{Home: t.TempDir()}
	write := func(s starting) {
		t.Helper()
		b, _ := json.Marshal(s)
		if err := os.WriteFile(l.Starting(), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	write(starting{PID: os.Getpid(), Phase: "migrating the store", Since: now, Beat: now})
	if _, ok := readStarting(l); !ok {
		t.Fatal("a fresh marker of a live process is not starting")
	}
	write(starting{PID: os.Getpid(), Phase: "migrating the store", Since: now.Add(-time.Minute), Beat: now.Add(-startingStale - time.Second)})
	if _, ok := readStarting(l); ok {
		t.Error("a marker not refreshed for startingStale is still waited for")
	}
	write(starting{PID: os.Getpid(), Phase: "migrating the store", Since: now.Add(-startingLimit - time.Second), Beat: now})
	if _, ok := readStarting(l); ok {
		t.Error("a marker older than startingLimit is still waited for")
	}
	write(starting{PID: os.Getpid(), Phase: "starting", Since: now})
	if _, ok := readStarting(l); ok {
		t.Error("a marker with no heartbeat is still waited for")
	}
}

// A starting daemon's marker is refreshed while it starts, so it outlives startingStale,
// and done removes it and nothing writes it after.
func TestStartMarkerHeartbeats(t *testing.T) {
	oldBeat, oldStale := startingBeat, startingStale
	t.Cleanup(func() { startingBeat, startingStale = oldBeat, oldStale })
	startingBeat, startingStale = 20*time.Millisecond, 150*time.Millisecond
	l := paths.Layout{Home: t.TempDir()}
	m := beginStarting(l, "starting")
	m.set("migrating the store (step 1 of 2)")
	time.Sleep(400 * time.Millisecond)
	s, ok := readStarting(l)
	if !ok || s.Phase != "migrating the store (step 1 of 2)" {
		t.Fatalf("the marker went stale while starting: %+v, %v", s, ok)
	}
	m.done()
	m.set("late")
	m.done()
	if _, err := os.Stat(l.Starting()); !os.IsNotExist(err) {
		t.Errorf("the marker is still there after done: %v", err)
	}
}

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
	if _, err := waitForDaemon(context.Background(), env, 50*time.Millisecond, nil); err == nil {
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
	if _, err := waitForDaemon(context.Background(), env, 50*time.Millisecond, nil); err == nil {
		t.Fatal("no daemon answered, yet the wait succeeded")
	}
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Skip("no true command")
	}
	if err := os.WriteFile(l.Starting(), []byte(`{"pid":`+strconv.Itoa(cmd.Process.Pid)+`,"phase":"migrating the store"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := waitForDaemon(context.Background(), env, 50*time.Millisecond, nil); err == nil {
		t.Fatal("no daemon answered, yet the wait succeeded")
	}
	if d := time.Since(t0); d > 5*time.Second {
		t.Errorf("waited %s for a daemon that is not starting", d)
	}
}

// Before a daemon writes its marker (launchd holding its start for the throttle, the
// binary still loading), the service manager saying the daemon is running or scheduled
// keeps the wait going past its limit, and the wait says so; once the manager says
// nothing is coming, the wait ends.
func TestWaitForDaemonWaitsWhileTheServiceManagerStartsIt(t *testing.T) {
	l := paths.Layout{Home: t.TempDir()}
	errOut := &bytes.Buffer{}
	env := Env{Stdout: io.Discard, Stderr: errOut, Layout: l}
	t0 := time.Now()
	active := func() bool { return time.Since(t0) < 1500*time.Millisecond }
	if _, err := waitForDaemon(context.Background(), env, 50*time.Millisecond, active); err == nil {
		t.Fatal("no daemon answered, yet the wait succeeded")
	}
	if d := time.Since(t0); d < 1400*time.Millisecond || d > 5*time.Second {
		t.Errorf("waited %s while the manager had the daemon starting for 1.5s", d)
	}
	if !strings.Contains(errOut.String(), serviceWaitNote) {
		t.Errorf("the wait did not say what it waits for: %q", errOut)
	}
}

// The manager's word is bounded by serviceLimit: a job it keeps running that never
// answers is not waited for forever.
func TestWaitForDaemonStopsWaitingForTheServiceManagerAtItsLimit(t *testing.T) {
	old := serviceLimit
	t.Cleanup(func() { serviceLimit = old })
	serviceLimit = 300 * time.Millisecond
	l := paths.Layout{Home: t.TempDir()}
	env := Env{Stdout: io.Discard, Stderr: io.Discard, Layout: l}
	t0 := time.Now()
	if _, err := waitForDaemon(context.Background(), env, 50*time.Millisecond, func() bool { return true }); err == nil {
		t.Fatal("no daemon answered, yet the wait succeeded")
	}
	if d := time.Since(t0); d < 250*time.Millisecond || d > 3*time.Second {
		t.Errorf("waited %s with serviceLimit 300ms", d)
	}
}

// A daemon that answers after the plain limit, while the manager still has it starting,
// is a start that worked: what launchd's throttle did to a restart.
func TestWaitForDaemonConnectsToASlowManagedStart(t *testing.T) {
	env := fakeDaemon(t, 202, "{}")
	rt, err := os.ReadFile(env.Layout.Runtime())
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(env.Layout.Runtime())
	go func() {
		time.Sleep(400 * time.Millisecond)
		os.WriteFile(env.Layout.Runtime(), rt, 0o600)
	}()
	if _, err := waitForDaemon(context.Background(), env, 50*time.Millisecond, func() bool { return true }); err != nil {
		t.Fatalf("a managed daemon that answered late was reported as failed: %v", err)
	}
}
