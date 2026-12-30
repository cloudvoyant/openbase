package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Tests ----------------------------------------------------------------------

func TestRootCommand(t *testing.T) {
	t.Run("given the root based command", func(t *testing.T) {
		for _, flag := range []string{"--help", "--version"} {
			t.Run("when requesting "+flag, func(t *testing.T) {
				// Arrange
				cmd := RootCommand()
				var out bytes.Buffer
				cmd.SetOut(&out)
				cmd.SetArgs([]string{flag})

				// Act
				err := cmd.Execute()

				// Assert
				t.Run("then it prints command metadata without error", func(t *testing.T) {
					require.NoError(t, err)
					require.NotEmpty(t, strings.TrimSpace(out.String()))
				})
			})
		}

		t.Run("when inspecting registered subcommands and aliases", func(t *testing.T) {
			// Arrange
			cmd := RootCommand()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"--help"})

			// Act
			err := cmd.Execute()

			// Assert
			t.Run("then projects, lookup, service (svc), and k8s are exposed", func(t *testing.T) {
				require.NoError(t, err)
				help := out.String()
				require.Contains(t, help, "projects")
				require.Contains(t, help, "lookup")
				require.Contains(t, help, "service")
				require.Contains(t, help, "k8s")

				svcCmd, _, findErr := cmd.Find([]string{"svc"})
				require.NoError(t, findErr)
				require.Equal(t, "service", svcCmd.Name())
			})
		})
	})
}
