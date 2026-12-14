// Package execx is the single process-execution chokepoint for the sdlc
// plugin: every package that needs to shell out does so through Run, and
// every retry loop goes through Retry. Centralizing both here means output
// capping and retry/backoff are each implemented exactly once, so no
// downstream package can reimplement — and possibly get wrong — either
// behavior.
//
// Run and Retry port the exec/maxBuffer/retry precedent in
// scripts/lib/git.js:20-70 to Go:
//
//   - Run mirrors exec()'s soft-fail contract: any failure other than an
//     output-cap overflow returns ("", err) rather than partial output,
//     just as the source returns null on failure.
//   - Output-cap overflow is the one failure mode that is never downgraded
//     to a soft fail: it always surfaces as the distinct ErrOutputCap,
//     matching the source's overflow-always-throws behavior, so a
//     truncated result can never masquerade as a complete one — even when
//     the command itself exited successfully.
//   - Retry mirrors retryExec()'s exponential backoff, retrying exactly
//     three times with a 1s/2s/4s delay between attempts.
package execx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
	"unicode"
)

// ErrOutputCap is returned by Run when a command's stdout would exceed
// Options.MaxBytes. Run never truncates output silently: overflow always
// surfaces as this distinct, non-nil error instead of a partial result that
// could be mistaken for a complete one.
var ErrOutputCap = errors.New("execx: output exceeded MaxBytes cap")

// ErrTimeout is returned by Run and RunAllowExit when a command runs longer
// than Options.Timeout. The process is killed and no output is returned.
var ErrTimeout = errors.New("execx: the command ran longer than its time limit")

// timeoutWaitDelay is how long a timed-out command may hold its output pipes
// open, after the kill, before Run stops waiting for them.
const timeoutWaitDelay = time.Second

// defaultMaxBytes is the ceiling applied when Options.MaxBytes is zero,
// mirroring the source's 50MB default (scripts/lib/git.js MAX_BUFFER).
const defaultMaxBytes = 50 << 20 // 50 MiB

// Options configures Run.
type Options struct {
	// Dir sets the command's working directory. Empty means the current
	// process's working directory.
	Dir string
	// MaxBytes caps the number of stdout bytes Run collects before
	// failing with ErrOutputCap. Zero means defaultMaxBytes (50MB).
	MaxBytes int64
	// Stdin, when non-nil, is piped to the command's standard input.
	Stdin io.Reader
	// KeepLeadingSpace makes Run trim only trailing whitespace from
	// stdout. Use it for output whose leading spaces carry meaning, such
	// as `git status --porcelain`, where " M a.go" starts with a status
	// column that is a space.
	KeepLeadingSpace bool
	// Timeout stops the command after this time. Zero means no limit.
	Timeout time.Duration
}

// newCommand builds the command of opt. When opt.Timeout is set, the command
// is killed after that time. The caller calls the returned stop function when
// the command ends.
func newCommand(cmd string, args []string, opt Options) (c *exec.Cmd, ctx context.Context, stop func()) {
	if opt.Timeout <= 0 {
		return exec.Command(cmd, args...), context.Background(), func() {}
	}
	ctx, cancel := context.WithTimeout(context.Background(), opt.Timeout)
	c = exec.CommandContext(ctx, cmd, args...)
	c.WaitDelay = timeoutWaitDelay
	return c, ctx, cancel
}

// timedOut reports whether ctx ended because the time limit passed.
func timedOut(ctx context.Context) bool {
	return errors.Is(ctx.Err(), context.DeadlineExceeded)
}

// Run executes cmd with args and returns its trimmed stdout.
//
// Any failure other than an output-cap overflow is a soft fail: Run returns
// an empty string alongside a non-nil error, discarding whatever partial
// stdout the command produced before failing — mirroring the source's
// null-return-on-failure behavior so callers never mistake partial output
// for a complete result.
//
// If the command writes more than opt.MaxBytes (default 50MB) to stdout,
// Run returns an error wrapping ErrOutputCap. This overflow case is never
// downgraded to a soft fail and takes precedence over any other outcome —
// it is returned even if the command's own exit code was success — matching
// the source's overflow-always-throws behavior.
func Run(cmd string, args []string, opt Options) (string, error) {
	maxBytes := opt.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxBytes
	}

	c, ctx, stop := newCommand(cmd, args, opt)
	defer stop()
	c.Dir = opt.Dir
	c.Stdin = opt.Stdin

	out := &cappedBuffer{limit: maxBytes}
	c.Stdout = out
	var stderr bytes.Buffer
	c.Stderr = &stderr

	runErr := c.Run()

	// Overflow takes precedence over any other outcome: even a command
	// that exits 0 after overflowing the cap must not have its truncated
	// output mistaken for a complete result.
	if out.exceeded {
		return "", fmt.Errorf("execx: %s: %w", cmd, ErrOutputCap)
	}
	if runErr != nil && timedOut(ctx) {
		return "", fmt.Errorf("execx: %s %s: %w", cmd, strings.Join(args, " "), ErrTimeout)
	}
	if runErr != nil {
		if stderrText := strings.TrimSpace(stderr.String()); stderrText != "" {
			return "", fmt.Errorf("execx: %s %s: %w: %s", cmd, strings.Join(args, " "), runErr, stderrText)
		}
		return "", fmt.Errorf("execx: %s %s: %w", cmd, strings.Join(args, " "), runErr)
	}

	if opt.KeepLeadingSpace {
		return strings.TrimRightFunc(out.buf.String(), unicode.IsSpace), nil
	}
	return strings.TrimSpace(out.buf.String()), nil
}

// RunAllowExit behaves like Run but never discards output because of a
// non-zero exit: it returns the exit code alongside the captured stdout and
// stderr (both trimmed), and only returns a non-nil error for failures that
// aren't a plain process exit (binary not found, etc). Use it for commands
// like `gh pr checks` whose exit code is itself meaningful data, not just a
// pass/fail signal — discarding their output on non-zero exit would throw
// away the very information the caller needs to classify the failure.
func RunAllowExit(cmd string, args []string, opt Options) (stdout, stderrText string, exitCode int, err error) {
	maxBytes := opt.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxBytes
	}
	c, ctx, stop := newCommand(cmd, args, opt)
	defer stop()
	c.Dir = opt.Dir
	c.Stdin = opt.Stdin
	out := &cappedBuffer{limit: maxBytes}
	c.Stdout = out
	var stderr bytes.Buffer
	c.Stderr = &stderr

	runErr := c.Run()
	if out.exceeded {
		return "", "", 0, fmt.Errorf("execx: %s: %w", cmd, ErrOutputCap)
	}
	if runErr != nil && timedOut(ctx) {
		return "", "", 0, fmt.Errorf("execx: %s %s: %w", cmd, strings.Join(args, " "), ErrTimeout)
	}
	stderrText = strings.TrimSpace(stderr.String())
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			return strings.TrimSpace(out.buf.String()), stderrText, exitErr.ExitCode(), nil
		}
		if stderrText != "" {
			return "", "", 0, fmt.Errorf("execx: %s %s: %w: %s", cmd, strings.Join(args, " "), runErr, stderrText)
		}
		return "", "", 0, fmt.Errorf("execx: %s %s: %w", cmd, strings.Join(args, " "), runErr)
	}
	return strings.TrimSpace(out.buf.String()), stderrText, 0, nil
}

// cappedBuffer accumulates writes up to limit bytes. Once the limit would be
// exceeded it stops copying into buf and just records that it was exceeded;
// it always reports a successful write to its caller (io.Copy, via
// exec.Cmd) so the command is left to run to completion instead of racing a
// stalled pipe against a reader that stopped early.
type cappedBuffer struct {
	buf      bytes.Buffer
	limit    int64
	exceeded bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if c.exceeded {
		return len(p), nil
	}
	if int64(c.buf.Len())+int64(len(p)) > c.limit {
		c.exceeded = true
		return len(p), nil
	}
	c.buf.Write(p)
	return len(p), nil
}

// retryAttempts is the number of retries Retry performs after the initial
// attempt (four attempts total), matching the "retries exactly 3 times"
// acceptance criteria.
const retryAttempts = 3

// retryBaseDelay is the delay before the first retry; it doubles before
// each subsequent retry, producing the 1s/2s/4s backoff sequence across the
// three retries above.
const retryBaseDelay = 1 * time.Second

// sleep performs Retry's backoff delay. It is a package variable — rather
// than a hardcoded time.Sleep call — so tests can inject a no-op clock and
// run the full retry sequence instantly instead of waiting on real
// wall-clock time.
var sleep = time.Sleep

// Retry calls fn and, if it returns a non-nil error, retries up to
// retryAttempts more times (four attempts total), waiting retryBaseDelay
// before the first retry and doubling the wait before each subsequent one
// (1s, 2s, 4s). It returns nil as soon as fn succeeds, or fn's last error if
// every attempt fails.
func Retry(fn func() error) error {
	err := fn()
	delay := retryBaseDelay
	for attempt := 1; attempt <= retryAttempts && err != nil; attempt++ {
		sleep(delay)
		err = fn()
		delay *= 2
	}
	return err
}
