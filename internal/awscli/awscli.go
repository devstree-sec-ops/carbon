// Package awscli runs the aws command line (preinstalled and logged in on AWS CloudShell).
// Reads always run; changes are only printed in dry-run mode.
package awscli

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

type CLI struct {
	Region string
	DryRun bool
	Out    io.Writer // where commands and dry-run lines are printed
	Bin    string    // default "aws"
}

func (c *CLI) cmd(args []string) *exec.Cmd {
	bin := c.Bin
	if bin == "" {
		bin = "aws"
	}
	x := exec.Command(bin, args...)
	x.Env = append(os.Environ(), "AWS_PAGER=", "AWS_DEFAULT_REGION="+c.Region)
	return x
}

// Read runs a command that changes nothing and returns its trimmed output.
func (c *CLI) Read(args ...string) (string, error) {
	var out, errb bytes.Buffer
	x := c.cmd(args)
	x.Stdout, x.Stderr = &out, &errb
	if err := x.Run(); err != nil {
		return "", fmt.Errorf("aws %s: %s", strings.Join(args[:min(2, len(args))], " "), strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// Exists runs a read command and reports whether it succeeded.
func (c *CLI) Exists(args ...string) bool {
	_, err := c.Read(args...)
	return err == nil
}

// Write runs a command that changes something. In dry-run mode it only prints it.
func (c *CLI) Write(args ...string) (string, error) {
	if c.DryRun {
		fmt.Fprintf(c.Out, "   would run: aws %s\n", shortArgs(args))
		return "", nil
	}
	return c.Read(args...)
}

// MustWrite is Write, adding what was being done to any error.
func (c *CLI) MustWrite(what string, args ...string) error {
	if _, err := c.Write(args...); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// shortArgs prints arguments, cutting long JSON documents so dry runs stay readable.
func shortArgs(args []string) string {
	var b strings.Builder
	for i, a := range args {
		if i > 0 {
			b.WriteByte(' ')
		}
		a = strings.Join(strings.Fields(a), " ")
		if len(a) > 90 {
			a = a[:87] + "..."
		}
		if strings.ContainsAny(a, " {}\"*`") {
			a = "'" + a + "'"
		}
		b.WriteString(a)
	}
	return b.String()
}
