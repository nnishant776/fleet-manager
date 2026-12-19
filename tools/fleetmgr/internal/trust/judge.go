package trust

// Verdict is what a commit is to the trusted commit of its branch.
type Verdict int

const (
	// First: the branch has no trusted commit yet.
	First Verdict = iota
	// Same: the commit is the trusted one.
	Same
	// Ahead: the commit follows the trusted one.
	Ahead
	// OnLine: a pinned commit that comes before the trusted one, on its line.
	OnLine
	// Behind: the commit comes before the trusted one, which refuses a tip:
	// most often a checkout that is not up to date, or an old commit served
	// again.
	Behind
	// Apart: the commit neither follows the trusted one nor comes before it:
	// an old commit served again, or a history rewritten.
	Apart
)

// Judge is the verdict on commit, against trusted, the trusted commit of its
// branch ("" for none). follows says whether a is b or an ancestor of it.
//
// A branch's tip is accepted when it is First, Same or Ahead. A pinned
// commit, such as the fleet-manager commit a flake.lock holds, is not the
// branch's tip: it may sit anywhere on the line, or on another branch that
// grew from it, so it is also accepted when it is OnLine.
func Judge(trusted, commit string, pinned bool, follows func(a, b string) (bool, error)) (Verdict, error) {
	switch {
	case trusted == "":
		return First, nil
	case trusted == commit:
		return Same, nil
	}
	ahead, err := follows(trusted, commit)
	if err != nil {
		return 0, err
	}
	if ahead {
		return Ahead, nil
	}
	// For a tip, a history that cannot tell is refused as Apart.
	behind, err := follows(commit, trusted)
	if err != nil && pinned {
		return 0, err
	}
	switch {
	case behind && pinned:
		return OnLine, nil
	case behind:
		return Behind, nil
	}
	return Apart, nil
}
