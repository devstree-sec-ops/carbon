package cmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/tejus-devstree/carbon/internal/repos"
)

func init() {
	var out string
	var force bool
	var srv repos.Server
	c := &cobra.Command{
		Use:   "import <repos.csv>",
		Short: "Convert the old codedeploy-setup repos.csv into repos.toml (once)",
		Long: `Converts repos.csv (repo,branch,app_dir,pm2_apps,static_src,static_target) into repos.toml.
A single pm2 app named name:port also sets port; static sites get type = "static".
The result is checked like any repos.toml, so duplicate ports or names show up here.`,
		Example: `  carbon import repos.csv --server-name devstree-development-001 --user ubuntu --codedeploy-app devstree-dev -o repos.toml`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in, err := os.Open(args[0])
			if err != nil {
				return err
			}
			defer in.Close()
			text, err := repos.CSVToTOML(in, srv)
			if err != nil {
				return err
			}
			if out == "" || out == "-" {
				fmt.Print(text)
				return nil
			}
			flag := os.O_WRONLY | os.O_CREATE | os.O_EXCL
			if force {
				flag = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
			}
			f, err := os.OpenFile(out, flag, 0o644)
			if err != nil {
				return fmt.Errorf("%w (use --force to overwrite)", err)
			}
			if _, err := f.WriteString(text); err != nil {
				f.Close()
				return err
			}
			fmt.Fprintln(os.Stderr, "wrote", out)
			return f.Close()
		},
	}
	c.Flags().StringVarP(&out, "output", "o", "", "file to write (default: print it)")
	c.Flags().BoolVar(&force, "force", false, "overwrite the output file")
	c.Flags().StringVar(&srv.Name, "server-name", "", "[server] name")
	c.Flags().StringVar(&srv.User, "user", "ubuntu", "[server] user")
	c.Flags().StringVar(&srv.CodeDeployApp, "codedeploy-app", "", "[server] codedeploy_app")
	rootCmd.AddCommand(c)
}
