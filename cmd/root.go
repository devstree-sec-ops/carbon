// Package cmd holds carbon's commands.
package cmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

// Set at build time: -ldflags "-X github.com/tejus-devstree/carbon/cmd.version=v0.1.0"
var (
	version = "dev"
	commit  = "none"
)

var rootCmd = &cobra.Command{
	Use:   "carbon",
	Short: "Set up Devstree dev servers: clone app repos, install server software, set up CodeDeploy",
	Long: `carbon sets up a Devstree dev server.

  On the server, as ubuntu:     carbon clone repos.csv
  On the server, as root:       sudo carbon install nginx postgres
  In AWS CloudShell:            carbon aws setup --env .env --repos repos.csv`,
	SilenceUsage:  true,
	SilenceErrors: true,
	Version:       version + " (" + commit + ")",
}

// Execute runs the command line and exits non-zero on error.
func Execute() {
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}
