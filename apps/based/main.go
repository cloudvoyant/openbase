package main

import (
	"os"

	"github.com/spf13/cobra"
)

// Public API -----------------------------------------------------------------

// RootCommand builds the independent `based` (alias `ob`) CLI command tree using default OS runners.
func RootCommand() *cobra.Command {
	return NewRootCommand(NewDefaultCLIOptions())
}

// NewRootCommand builds the `based` CLI command tree with injectable CLIOptions for testing.
func NewRootCommand(opts *CLIOptions) *cobra.Command {
	if opts == nil {
		opts = NewDefaultCLIOptions()
	}
	root := &cobra.Command{
		Use:           "based",
		Short:         "OpenBase CLI for shared-backend discovery, service probing, and local Kubernetes",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: false,
	}
	root.PersistentFlags().StringVar(&opts.BackendURL, "backend", opts.BackendURL, "Pulumi state backend URL (defaults to PULUMI_BACKEND_URL or Pulumi.yaml)")
	root.PersistentFlags().StringVar(&opts.Org, "org", opts.Org, "Pulumi organization slug (auto-detected from backend stacks if omitted)")
	registerSubcommands(root, opts)
	return root
}

// Private helpers ------------------------------------------------------------

var version = "dev"

func registerSubcommands(root *cobra.Command, opts *CLIOptions) {
	root.AddCommand(
		newProjectsCommand(opts),
		newLookupCommand(opts),
		newServiceCommand(opts),
		newK8sCommand(opts),
	)
}

func main() {
	if err := RootCommand().Execute(); err != nil {
		os.Exit(1)
	}
}
