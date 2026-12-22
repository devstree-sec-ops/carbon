package cmd

import (
	"testing"

	"github.com/tejus-devstree/carbon/internal/repos"
)

func TestTemplateIsValid(t *testing.T) {
	c, err := repos.Load("../templates/carbon.toml")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.ForAWS(); err == nil {
		t.Error("the unchanged example must not reach AWS")
	}
	if len(c.Repos) != 3 {
		t.Errorf("%d repos", len(c.Repos))
	}
}
