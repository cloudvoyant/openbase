package main

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/cloudvoyant/openbase/libs/openbase"
)

// Public API -----------------------------------------------------------------

// RootCommand builds the independent `based` (alias `ob`) CLI command tree using default OS runners.
func RootCommand() *cobra.Command {
	return NewRootCommand(NewDefaultBasedContext())
}

// NewRootCommand builds the `based` CLI command tree with an injectable BasedContext for testing.
func NewRootCommand(bctx *BasedContext) *cobra.Command {
	if bctx == nil {
		bctx = NewDefaultBasedContext()
	}
	if bctx.Client == nil {
		bctx.Client = openbase.NewClient(openbase.BackendConfig{}, "")
	}
	backend := bctx.backend()
	root := &cobra.Command{
		Use:           "based",
		Short:         "OpenBase CLI for shared-backend discovery, service probing, and platform Kubernetes inspection",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: false,
		PersistentPreRun: func(cmd *cobra.Command, _ []string) {
			bctx.configureLogger(cmd.ErrOrStderr())
		},
	}
	root.PersistentFlags().StringVar(&backend.URL, "backend", backend.URL, "Pulumi state backend URL (defaults to PULUMI_BACKEND_URL or Pulumi.yaml)")
	root.PersistentFlags().StringVar(&backend.Org, "org", backend.Org, "Pulumi organization slug (auto-detected from backend stacks if omitted)")
	root.PersistentFlags().BoolVar(&bctx.Verbose, "verbose", bctx.Verbose, "Emit structured debug logs to stderr")
	registerSubcommands(root, bctx)
	return root
}

// Private helpers ------------------------------------------------------------

var version = "dev"

func registerSubcommands(root *cobra.Command, bctx *BasedContext) {
	root.AddCommand(
		newProjectsCommand(bctx),
		newLookupCommand(bctx),
		newServiceCommand(bctx),
		newK8sCommand(bctx),
	)
}

func main() {
	if err := RootCommand().Execute(); err != nil {
		os.Exit(1)
	}
}
