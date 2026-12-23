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

  On the server, as ubuntu:     carbon clone
  On the server, as root:       sudo carbon install all
  On the server, as ubuntu:     carbon start
  On the server, as root:       sudo carbon deploy
  Start a new server's repo:    carbon new server <owner>/<name>
  In the server's repo:         carbon nginx
  In AWS CloudShell:            carbon aws setup

The server, its AWS account and its repos are described in one file, carbon.toml.`,
	SilenceUsage:  true,
	SilenceErrors: true,
	Version:       version + " (" + commit + ")",
}

// fileArg is the config file named on the command line, or carbon.toml in this folder.
func fileArg(args []string) string {
	if len(args) > 0 {
		return args[0]
	}
	return "carbon.toml"
}

// Execute runs the command line and exits non-zero on error.
func Execute() {
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}
