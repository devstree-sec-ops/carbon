package cmd

import (
	"testing"

	"github.com/tejus-devstree/carbon/internal/envfile"
	"github.com/tejus-devstree/carbon/internal/repos"
)

func TestTemplatesMatchTheCode(t *testing.T) {
	if _, err := repos.Load("../templates/repos.toml"); err != nil {
		t.Error(err)
	}
	v, err := envfile.Load("../templates/aws.env")
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range awsRequired {
		if _, ok := v[k]; !ok {
			t.Errorf("templates/aws.env lacks %s", k)
		}
	}
}
