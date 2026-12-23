// Package cmd holds carbon's commands.
package cmd

import (
	"fmt"
	"os"
	"runtime"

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

// These work on the server itself (packages, clones, PM2, /etc/nginx).
var serverCommands = map[string]bool{"install": true, "clone": true, "start": true, "deploy": true}

// Execute runs the command line and exits non-zero on error.
func Execute() {
	rootCmd.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		if runtime.GOOS != "linux" && cmd.Parent() == rootCmd && serverCommands[cmd.Name()] {
			return fmt.Errorf("carbon %s runs on the Ubuntu server, not on this computer: log in to the server and run it there", cmd.Name())
		}
		return nil
	}
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}
