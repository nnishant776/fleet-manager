package flows

import (
	"slices"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

// Every flow that takes a checkout or a repository starts by bringing the
// tool's clone up to date (cloneSync), and every one that takes a checkout,
// but trust signers, which is that comparison itself, then compares its keys
// with the ones you trust (signersCheck). Each flow lists these steps itself;
// this holds every flow to it, a new one too.
func TestFlowsStartWithTheCloneAndTheSignersCheck(t *testing.T) {
	for _, f := range All() {
		has := func(name string) bool {
			return slices.ContainsFunc(f.Inputs, func(in engine.Input) bool { return in.Name == name })
		}
		var want []string
		if has("flake") || has("repo") {
			want = append(want, cloneSync.Title)
		}
		if f != TrustSigners && has("flake") {
			want = append(want, signersCheck.Title)
		}
		name := strings.Join(f.Path, " ")
		var got []string
		for i, s := range f.Steps {
			if i < len(want) {
				got = append(got, s.Title)
			} else if s.Title == cloneSync.Title || s.Title == signersCheck.Title {
				t.Errorf("%s: %q is step %d too", name, s.Title, i+1)
			}
		}
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("%s starts with %q, want %q", name, got, want)
		}
	}
}
