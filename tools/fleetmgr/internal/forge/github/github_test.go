package github

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/forge"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/run"
)

var repo = forge.Repo{Host: forge.GitHub, Owner: "example-org", Name: "inventory"}

func found(string) (string, error) { return "/bin/gh", nil }

func TestTheCommandsAreThoseAPersonWouldRun(t *testing.T) {
	var keyFile, keyText string
	fake := &run.Fake{Respond: func(s run.Spec) (run.Result, error) {
		if len(s.Args) > 3 && s.Args[1] == "deploy-key" && s.Args[2] == "add" {
			keyFile = s.Args[3]
			b, _ := os.ReadFile(keyFile)
			keyText = string(b)
		}
		return run.Result{}, nil
	}}
	f := Forge{Runner: fake, LookPath: found}
	ctx := context.Background()
	for _, err := range []error{
		f.Ready(ctx),
		f.AddDeployKey(ctx, repo, "laptop1", "ssh-ed25519 AAAA fleet-config@laptop1"),
		f.DeleteDeployKey(ctx, repo, 42),
		f.DispatchWorkflow(ctx, repo, "deliver.yml", "main"),
		f.OpenPullRequest(ctx, repo, "main", "signers", "a title", "a body"),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	want := []string{
		"gh auth status",
		"gh repo deploy-key add " + run.Quote(keyFile) + " --repo example-org/inventory --title laptop1",
		"gh repo deploy-key delete 42 --repo example-org/inventory",
		"gh workflow run deliver.yml --repo example-org/inventory --ref main",
		"gh pr create --repo example-org/inventory --base main --head signers --title 'a title' --body 'a body'",
	}
	if got := fake.Commands(); !slices.Equal(got, want) {
		t.Errorf("ran\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if keyText != "ssh-ed25519 AAAA fleet-config@laptop1\n" {
		t.Errorf("the key file held %q", keyText)
	}
	if _, err := os.Stat(keyFile); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the key file %s is left: %v", keyFile, err)
	}
	if !fake.Ran[0].Silent || fake.Ran[0].Changes {
		t.Errorf("the login check: %+v", fake.Ran[0])
	}
	for _, s := range fake.Ran[1:] {
		if !s.Changes {
			t.Errorf("%s is not marked as a change", s)
		}
	}
}

func TestDeployKeysReadsWhatGitHubLists(t *testing.T) {
	fake := &run.Fake{Respond: func(s run.Spec) (run.Result, error) {
		return run.Result{Stdout: `[{"id":7,"key":"ssh-ed25519 AAAA","title":"laptop1","read_only":true,"verified":true}]`}, nil
	}}
	keys, err := Forge{Runner: fake, LookPath: found}.DeployKeys(context.Background(), repo)
	if err != nil || len(keys) != 1 || keys[0] != (forge.DeployKey{ID: 7, Key: "ssh-ed25519 AAAA", Title: "laptop1", ReadOnly: true}) {
		t.Fatalf("%+v, %v", keys, err)
	}
	if got := fake.Commands(); len(got) != 1 || got[0] != "gh api repos/example-org/inventory/keys" || !fake.Ran[0].Quiet || fake.Ran[0].Changes {
		t.Errorf("ran %v, %+v", got, fake.Ran)
	}
}

func TestReadyWithoutGh(t *testing.T) {
	fake := &run.Fake{}
	missing := func(string) (string, error) { return "", errors.New("not found") }
	if err := (Forge{Runner: fake, LookPath: missing}).Ready(context.Background()); err == nil || len(fake.Ran) != 0 {
		t.Errorf("%v, ran %v", err, fake.Commands())
	}
}
