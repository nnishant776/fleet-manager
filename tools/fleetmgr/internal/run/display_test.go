package run

import "testing"

func TestDisplayIsTheLineAPersonReads(t *testing.T) {
	ssh := Spec{Name: "ssh", Args: []string{"-S", "/tmp/sock", "admin@pi1", "true"}, LiveOnly: map[int]bool{0: true, 1: true}}
	for _, tc := range []struct {
		name string
		s    Spec
		dry  bool
		want string
	}{
		{"plain", Spec{Name: "git", Args: []string{"commit", "-m", "two words"}}, false, `git commit -m 'two words'`},
		{"in a folder", Spec{Name: "git", Args: []string{"status"}, Dir: "/srv/my repo"}, false, `cd '/srv/my repo' && git status`},
		{"in this folder", Spec{Name: "git", Args: []string{"status"}, Dir: "."}, false, `git status`},
		{"stdin", Spec{Name: "age", Args: []string{"-d"}, Stdin: "secret", StdinNote: "the key"}, false, `age -d   # the key on stdin`},
		{"env, hidden left out", Spec{Name: "sops", Env: []string{"A=1"}, Hidden: []string{"SOPS_AGE_KEY=x"}}, false, `A=1 sops`},
		{"live run", ssh, false, `ssh -S /tmp/sock admin@pi1 true`},
		{"dry run", ssh, true, `ssh admin@pi1 true`},
	} {
		if got := Display(tc.s, tc.dry); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	if len(ssh.Args) != 4 {
		t.Errorf("Display changed the spec's arguments: %q", ssh.Args)
	}
}
