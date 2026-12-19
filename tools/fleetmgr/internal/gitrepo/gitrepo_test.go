package gitrepo

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/run"
)

func TestArgs(t *testing.T) {
	cases := []struct {
		got, want []string
	}{
		{In("/r", "status"), []string{"-C", "/r", "status"}},
		{VerifyCommit("", "HEAD"), []string{"verify-commit", "HEAD"}},
		{VerifyCommit("{{.signers}}", "HEAD"), []string{"-c", "gpg.ssh.allowedSignersFile={{.signers}}", "verify-commit", "HEAD"}},
		{VerifyTag("/s", "refs/fleet/delivery/pi1"), []string{"-c", "gpg.ssh.allowedSignersFile=/s", "-c", "gpg.format=ssh", "verify-tag", "refs/fleet/delivery/pi1"}},
	}
	for _, c := range cases {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
	if Short("0123456789abcdef") != "0123456789ab" || Short("abc") != "abc" {
		t.Error("Short")
	}
}

// fails is a git that exits with code, as a runner reports it.
func fails(code int) (run.Result, error) {
	return run.Result{Code: code}, fmt.Errorf("exit status %d", code)
}

// repo is a checkout read through a fake that answers with answer, by the
// git subcommand line (what follows -C /r).
func repo(answer func(line string) (run.Result, error)) (Repo, *run.Fake) {
	fake := &run.Fake{Respond: func(s run.Spec) (run.Result, error) {
		if !s.Silent {
			return run.Result{}, errors.New("a Repo command is shown: " + s.String())
		}
		return answer(strings.Join(s.Args[2:], " "))
	}}
	return Repo{Dir: "/r", Runner: fake}, fake
}

func TestCommitOf(t *testing.T) {
	r, fake := repo(func(line string) (run.Result, error) {
		if line == "rev-parse --verify -q main^{commit}" {
			return run.Result{Stdout: "abc123\n"}, nil
		}
		return fails(1)
	})
	if c, err := r.CommitOf(context.Background(), "main"); err != nil || c != "abc123" {
		t.Errorf("CommitOf(main) = %q, %v", c, err)
	}
	if !slices.Equal(fake.Commands(), []string{"git -C /r rev-parse --verify -q 'main^{commit}'"}) {
		t.Errorf("ran %q", fake.Commands())
	}
	if _, err := r.CommitOf(context.Background(), "nope"); err == nil || !strings.Contains(err.Error(), "nope is no commit in /r") {
		t.Errorf("CommitOf(nope): %v", err)
	}
}

func TestFollows(t *testing.T) {
	cases := []struct {
		name      string
		shallow   bool
		hasA      bool
		ancestor  int // merge-base's exit code
		want      bool
		wantError bool
	}{
		{"an ancestor", false, true, 0, true, false},
		{"not an ancestor", false, true, 1, false, false},
		{"a commit the checkout lacks", false, false, 0, false, false},
		{"a shallow clone that cannot tell", true, true, 1, false, true},
		{"a shallow clone that lacks the commit", true, false, 0, false, true},
		{"git failing", false, true, 128, false, true},
	}
	for _, c := range cases {
		r, _ := repo(func(line string) (run.Result, error) {
			switch {
			case line == "rev-parse --is-shallow-repository":
				return run.Result{Stdout: map[bool]string{true: "true\n", false: "false\n"}[c.shallow]}, nil
			case strings.HasPrefix(line, "cat-file -e"):
				if !c.hasA {
					return fails(1)
				}
				return run.Result{}, nil
			case strings.HasPrefix(line, "merge-base --is-ancestor a b"):
				if c.ancestor != 0 {
					return fails(c.ancestor)
				}
				return run.Result{}, nil
			}
			return fails(2)
		})
		got, err := r.Follows(context.Background(), "a", "b")
		if got != c.want || (err != nil) != c.wantError {
			t.Errorf("%s: Follows = %v, %v", c.name, got, err)
		}
	}
	r, fake := repo(func(string) (run.Result, error) { return fails(2) })
	if ok, err := r.Follows(context.Background(), "a", "a"); !ok || err != nil || len(fake.Ran) != 0 {
		t.Errorf("a commit follows itself, without asking git: %v, %v, ran %q", ok, err, fake.Commands())
	}
}

func TestSignatures(t *testing.T) {
	out := "h1\x1fG\x1fSHA256:k1\x1fsigned\n" +
		"h2\x1fN\x1f\x1funsigned\n" +
		"not a commit line\n" +
		"h3\x1fU\x1fSHA256:k3\x1fby an unknown key\n"
	r, fake := repo(func(line string) (run.Result, error) {
		if line == "-c gpg.ssh.allowedSignersFile=/s log --format=%H%x1f%G?%x1f%GK%x1f%s base..tip" {
			return run.Result{Stdout: out}, nil
		}
		return fails(1)
	})
	got, err := r.Signatures(context.Background(), "/s", "base", "tip")
	if err != nil {
		t.Fatalf("Signatures: %v (ran %q)", err, fake.Commands())
	}
	want := []Signed{
		{"h1", "G", "SHA256:k1", "signed"},
		{"h2", "N", "", "unsigned"},
		{"h3", "U", "SHA256:k3", "by an unknown key"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("Signatures =\n %q\nwant\n %q", got, want)
	}
	if !got[0].Good() || got[1].Good() || got[2].Good() {
		t.Error("only a G status is good")
	}
	empty, _ := repo(func(string) (run.Result, error) { return run.Result{Stdout: "\n"}, nil })
	if got, err := empty.Signatures(context.Background(), "", "a", "b"); err != nil || len(got) != 0 {
		t.Errorf("an empty range: %q, %v", got, err)
	}
}

func TestOrigin(t *testing.T) {
	r, _ := repo(func(line string) (run.Result, error) {
		if line == "remote get-url origin" {
			return run.Result{Stdout: "git@forge:example-org/inventory.git\n"}, nil
		}
		return fails(1)
	})
	if o, err := r.Origin(context.Background()); err != nil || o != "git@forge:example-org/inventory.git" {
		t.Errorf("Origin = %q, %v", o, err)
	}
}
