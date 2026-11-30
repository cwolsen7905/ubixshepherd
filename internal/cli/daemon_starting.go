package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/paths"
)

// A daemon that is starting writes Layout.Starting: its pid and what it is doing, such as
// migrating the store, which can take minutes on a large one. A command waiting for it to
// answer keeps waiting while that process is alive, up to startingLimit, and says what it
// waits for, instead of reporting a start that failed. The file is removed once the daemon
// is about to listen, and whenever it exits before that.
type starting struct {
	PID   int       `json:"pid"`
	Phase string    `json:"phase"`
	Since time.Time `json:"since"`
}

var (
	// startingLimit bounds the wait for a daemon that says it is still starting.
	startingLimit = 30 * time.Minute
	// startingNote is how often the wait says it is still waiting, when nothing changed.
	startingNote = 15 * time.Second
)

// writeStarting records this process as a daemon starting since since, doing phase. It is
// written whole (a temporary file renamed), so a reader never sees half of it.
func writeStarting(l paths.Layout, phase string, since time.Time) error {
	b, err := json.Marshal(starting{PID: os.Getpid(), Phase: phase, Since: since})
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

// readStarting returns the daemon that says it is starting, if its process is alive.
func readStarting(l paths.Layout) (starting, bool) {
	s, err := readStartingFile(l)
	if err != nil || s.PID <= 0 || !processAlive(s.PID) {
		return starting{}, false
	}
	return s, true
}

func (s starting) String() string {
	return fmt.Sprintf("pid %d, %s for %s", s.PID, s.Phase, time.Since(s.Since).Round(time.Second))
}
