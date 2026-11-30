package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/paths"
)

// A daemon that is starting writes Layout.Starting: its pid and what it is doing, such as
// migrating the store, which can take minutes on a large one. A command waiting for it to
// answer keeps waiting while that process is alive, up to startingLimit, and says what it
// waits for, instead of reporting a start that failed. The daemon refreshes the file every
// startingBeat until it has written its runtime file, and removes it then or when it exits
// before that. A file not refreshed for startingStale was left by a daemon that died (a
// SIGKILL runs no cleanup), so its pid, perhaps reused by now, is not waited for.
type starting struct {
	PID   int       `json:"pid"`
	Phase string    `json:"phase"`
	Since time.Time `json:"since"`
	// Beat is when the daemon last refreshed the file.
	Beat time.Time `json:"beat"`
}

var (
	// startingLimit bounds the wait for a daemon that says it is still starting.
	startingLimit = 30 * time.Minute
	// startingNote is how often the wait says it is still waiting, when nothing changed.
	startingNote = 15 * time.Second
	// startingBeat is how often a starting daemon refreshes the file.
	startingBeat = 5 * time.Second
	// startingStale is how old a refresh may be before the file counts as left behind.
	startingStale = 30 * time.Second
	// serviceLimit bounds the wait for a daemon its service manager says is running or
	// about to start, before it writes the file: launchd holds a start back for its
	// throttle interval (10 seconds), and loading the binary takes a moment more.
	serviceLimit = 2 * time.Minute
)

// serviceWaitNote is what the wait says while only the service manager vouches for the
// daemon.
const serviceWaitNote = "the service manager is still starting the daemon; waiting"

// writeStarting records this process as a daemon starting since since, doing phase,
// refreshed now. It is written whole (a temporary file renamed), so a reader never sees
// half of it.
func writeStarting(l paths.Layout, phase string, since time.Time) error {
	b, err := json.Marshal(starting{PID: os.Getpid(), Phase: phase, Since: since, Beat: time.Now()})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(l.Starting()), ".daemon-starting-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), l.Starting())
}

// clearStarting removes the file if this process wrote it.
func clearStarting(l paths.Layout) {
	if s, err := readStartingFile(l); err == nil && s.PID == os.Getpid() {
		os.Remove(l.Starting())
	}
}

func readStartingFile(l paths.Layout) (starting, error) {
	var s starting
	b, err := os.ReadFile(l.Starting())
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(b, &s)
}

// readStarting returns the daemon that says it is starting, if its process is alive and
// it refreshed the file lately, within startingLimit of its start.
func readStarting(l paths.Layout) (starting, bool) {
	s, err := readStartingFile(l)
	if err != nil || s.PID <= 0 || time.Since(s.Beat) > startingStale ||
		time.Since(s.Since) > startingLimit || !processAlive(s.PID) {
		return starting{}, false
	}
	return s, true
}

func (s starting) String() string {
	return fmt.Sprintf("pid %d, %s for %s", s.PID, s.Phase, time.Since(s.Since).Round(time.Second))
}

// startMarker keeps Layout.Starting current while this daemon starts: set changes the
// phase, a heartbeat refreshes it every startingBeat, and done stops the heartbeat and
// removes the file.
type startMarker struct {
	l     paths.Layout
	since time.Time
	mu    sync.Mutex // held across each write, so a refresh never puts back an old phase
	phase string
	ended bool // done was called: write nothing more
	stop  chan struct{}
	beat  sync.WaitGroup
	once  sync.Once
}

func beginStarting(l paths.Layout, phase string) *startMarker {
	m := &startMarker{l: l, since: time.Now(), phase: phase, stop: make(chan struct{})}
	m.write()
	m.beat.Add(1)
	go func() {
		defer m.beat.Done()
		t := time.NewTicker(startingBeat)
		defer t.Stop()
		for {
			select {
			case <-m.stop:
				return
			case <-t.C:
				m.write()
			}
		}
	}()
	return m
}

func (m *startMarker) write() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.ended {
		_ = writeStarting(m.l, m.phase, m.since)
	}
}

func (m *startMarker) set(phase string) {
	m.mu.Lock()
	m.phase = phase
	m.mu.Unlock()
	m.write()
}

// done stops the heartbeat, then removes the file; it may be called more than once.
func (m *startMarker) done() {
	m.once.Do(func() {
		m.mu.Lock()
		m.ended = true
		m.mu.Unlock()
		close(m.stop)
		m.beat.Wait()
		clearStarting(m.l)
	})
}
