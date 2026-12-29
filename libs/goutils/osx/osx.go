// Package osx provides OS process execution and temporary file helpers shared across OpenBase packages.
package osx

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// Public API -----------------------------------------------------------------

// ExecSpec describes an external process invocation executed by CommandRunner.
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
}

// CommandRunner executes external CLI binaries so callers can swap in fakes during unit tests.
type CommandRunner interface {
	Run(ctx context.Context, spec ExecSpec) (string, error)
	RunStreaming(ctx context.Context, spec ExecSpec) error
}

// OSRunner implements CommandRunner using os/exec.
type OSRunner struct{}

// Run executes spec, capturing stdout and returning a formatted error with stderr/stdout details on failure.
func (OSRunner) Run(ctx context.Context, spec ExecSpec) (string, error) {
	cmd := buildExecCmd(ctx, spec)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return stdout.String(), fmt.Errorf("%s %s failed: %w: %s", spec.Name, strings.Join(spec.Args, " "), err, msg)
	}
	return stdout.String(), nil
}

// RunStreaming executes spec while streaming output directly to spec.Stdout and spec.Stderr.
func (OSRunner) RunStreaming(ctx context.Context, spec ExecSpec) error {
	cmd := buildExecCmd(ctx, spec)
	cmd.Stdout = spec.Stdout
	cmd.Stderr = spec.Stderr
	return cmd.Run()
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
