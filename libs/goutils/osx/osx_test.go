package osx

import (
	"bytes"
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// Tests ----------------------------------------------------------------------

func TestOSExtensions(t *testing.T) {
	t.Run("given OSRunner", func(t *testing.T) {
		runner := OSRunner{}

		t.Run("when running a command with Run, then stdout is returned", func(t *testing.T) {
			// Act
			out, err := runner.Run(context.Background(), ExecSpec{
				Name: "sh",
				Args: []string{"-c", "printf hello"},
			})

			// Assert
			require.NoError(t, err)
			require.Equal(t, "hello", out)
		})

		t.Run("when running a command with RunStreaming, then stdout is streamed", func(t *testing.T) {
			// Arrange
			var stdout bytes.Buffer

			// Act
			err := runner.RunStreaming(context.Background(), ExecSpec{
				Name:   "sh",
				Args:   []string{"-c", "printf stream-ok"},
				Stdout: &stdout,
			})

			// Assert
			require.NoError(t, err)
			require.Equal(t, "stream-ok", stdout.String())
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
