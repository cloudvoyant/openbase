// Package osx provides OS process execution and temporary file helpers with optional slog tracing.
package osx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Public API -----------------------------------------------------------------

// ExecSpec describes an external process invocation executed by Run or RunStreaming.
type ExecSpec struct {
	// Name is the executable name or path.
	Name string
	// Args lists command-line arguments passed to Name.
	Args []string
	// Env lists extra KEY=VALUE pairs appended to the inherited OS environment.
	Env []string
	// Dir optionally sets the working directory for the process.
	Dir string
	// Stdin optionally provides standard input to the process.
	Stdin io.Reader
	// Stdout sets the writer for RunStreaming output.
	Stdout io.Writer
	// Stderr sets the writer for RunStreaming error output.
	Stderr io.Writer
	// Logger optionally emits structured debug/error command execution events for E2E verifiability.
	Logger *slog.Logger
}

// Run executes spec, captures stdout, and emits optional structured slog events with duration and exit status.
func Run(ctx context.Context, spec ExecSpec) (string, error) {
	start := time.Now()
	logExecStart(spec)
	cmd := buildExecCmd(ctx, spec)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		logExecDone(spec, time.Since(start), err)
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return stdout.String(), fmt.Errorf("%s %s failed: %w: %s", spec.Name, strings.Join(spec.Args, " "), err, msg)
	}
	logExecDone(spec, time.Since(start), nil)
	return stdout.String(), nil
}

// RunStreaming executes spec while streaming directly to spec.Stdout and spec.Stderr with optional slog tracing.
func RunStreaming(ctx context.Context, spec ExecSpec) error {
	start := time.Now()
	logExecStart(spec)
	cmd := buildExecCmd(ctx, spec)
	cmd.Stdout = spec.Stdout
	cmd.Stderr = spec.Stderr
	err := cmd.Run()
	logExecDone(spec, time.Since(start), err)
	return err
}

// WriteTempFile writes content to a new temporary file with mode perm and returns its path and cleanup func.
func WriteTempFile(pattern, content string, perm os.FileMode) (string, func(), error) {
	f, err := os.CreateTemp("", pattern)
	if err != nil {
		return "", func() {}, err
	}
	path := f.Name()
	if err := f.Chmod(perm); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", func() {}, err
	}
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", func() {}, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", func() {}, err
	}
	return path, func() { _ = os.Remove(path) }, nil
}

// Private helpers ------------------------------------------------------------

func buildExecCmd(ctx context.Context, spec ExecSpec) *exec.Cmd {
	cmd := exec.CommandContext(ctx, spec.Name, spec.Args...)
	if spec.Dir != "" {
		cmd.Dir = spec.Dir
	}
	if spec.Stdin != nil {
		cmd.Stdin = spec.Stdin
	}
	if len(spec.Env) > 0 {
		cmd.Env = append(os.Environ(), spec.Env...)
	}
	return cmd
}

func logExecStart(spec ExecSpec) {
	if spec.Logger == nil {
		return
	}
	spec.Logger.Debug("osx.exec.start",
		"cmd", spec.Name,
		"args", strings.Join(spec.Args, " "),
		"dir", spec.Dir,
	)
}

func logExecDone(spec ExecSpec, dur time.Duration, err error) {
	if spec.Logger == nil {
		return
	}
	code := exitCodeOf(err)
	if err != nil {
		spec.Logger.Error("osx.exec.failed",
			"cmd", spec.Name,
			"args", strings.Join(spec.Args, " "),
			"exit_code", code,
			"duration_ms", dur.Milliseconds(),
			"error", err.Error(),
		)
		return
	}
	spec.Logger.Debug("osx.exec.done",
		"cmd", spec.Name,
		"exit_code", code,
		"duration_ms", dur.Milliseconds(),
	)
}

func exitCodeOf(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return 1
}
