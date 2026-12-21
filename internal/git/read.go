package git

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/ubixsys/ubixshepherd/internal/redact"
)

// Output runs git in dir and returns at most max bytes of its stdout as they are, not
// trimmed (a file's content keeps its whitespace). over says stdout went past max. A
// failure's error carries git's stderr, redacted, like Run's; it never carries stdout.
func Output(ctx context.Context, dir string, max int64, args ...string) (out []byte, over bool, err error) {
	return OutputExit(ctx, dir, max, 0, args...)
}

// OutputExit is Output for a command whose exit status ok (besides 0) is not a failure:
// git grep's 1, which says nothing matched.
func OutputExit(ctx context.Context, dir string, max int64, ok int, args ...string) (out []byte, over bool, err error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0")
	if os.Getenv("GIT_SSH_COMMAND") == "" {
		cmd.Env = append(cmd.Env, "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
	}
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	out, rerr := io.ReadAll(io.LimitReader(pipe, max+1))
	if int64(len(out)) > max {
		out, over = out[:max], true
		_ = cmd.Process.Kill()
	}
	_, _ = io.Copy(io.Discard, pipe)
	werr := cmd.Wait()
	switch {
	case over:
		return out, true, nil
	case rerr != nil:
		return nil, false, rerr
	case werr != nil && ok != 0 && exitCode(werr) == ok:
		return out, false, nil
	case werr != nil:
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = werr.Error()
		}
		return nil, false, fmt.Errorf("git %s: %s", strings.Join(args, " "), redact.String(msg))
	}
	return out, false, nil
}

func exitCode(err error) int {
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode()
	}
	return -1
}
