package osx

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// Tests ----------------------------------------------------------------------

func TestOSExtensions(t *testing.T) {
	t.Run("given Run and RunStreaming with an injected slog.Logger", func(t *testing.T) {
		t.Run("when running a command with Run, then stdout is returned and structured start/done events are logged", func(t *testing.T) {
			// Arrange
			var logBuf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

			// Act
			out, err := Run(context.Background(), ExecSpec{
				Name:   "sh",
				Args:   []string{"-c", "printf hello"},
				Logger: logger,
			})

			// Assert
			require.NoError(t, err)
			require.Equal(t, "hello", out)
			require.Contains(t, logBuf.String(), `"msg":"osx.exec.start"`)
			require.Contains(t, logBuf.String(), `"msg":"osx.exec.done"`)
			require.Contains(t, logBuf.String(), `"exit_code":0`)
		})

		t.Run("when running a command with RunStreaming, then stdout is streamed directly", func(t *testing.T) {
			// Arrange
			var stdout bytes.Buffer

			// Act
			err := RunStreaming(context.Background(), ExecSpec{
				Name:   "sh",
				Args:   []string{"-c", "printf stream-ok"},
				Stdout: &stdout,
			})

			// Assert
			require.NoError(t, err)
			require.Equal(t, "stream-ok", stdout.String())
		})

		t.Run("when a command exits non-zero, then an error and structured osx.exec.failed event are emitted", func(t *testing.T) {
			// Arrange
			var logBuf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

			// Act
			_, err := Run(context.Background(), ExecSpec{
				Name:   "sh",
				Args:   []string{"-c", "echo boom >&2; exit 7"},
				Logger: logger,
			})

			// Assert
			require.Error(t, err)
			require.Contains(t, err.Error(), "boom")
			require.Contains(t, logBuf.String(), `"msg":"osx.exec.failed"`)
			require.Contains(t, logBuf.String(), `"exit_code":7`)
		})
	})

	t.Run("given WriteTempFile", func(t *testing.T) {
		t.Run("when writing content with 0600 permissions, then file exists with exact content and cleanup removes it", func(t *testing.T) {
			// Act
			path, cleanup, err := WriteTempFile("osx-test-*.yaml", "secret-data", 0o600)

			// Assert
			require.NoError(t, err)
			info, statErr := os.Stat(path)
			require.NoError(t, statErr)
			require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
			data, readErr := os.ReadFile(path)
			require.NoError(t, readErr)
			require.Equal(t, "secret-data", string(data))

			cleanup()
			_, statErr = os.Stat(path)
			require.ErrorIs(t, statErr, os.ErrNotExist)
		})
	})
}
