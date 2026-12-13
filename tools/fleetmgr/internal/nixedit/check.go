package nixedit

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Tools runs Nix's own parser (nix-instantiate --parse) and nixfmt, the
// two programs every check leans on. Run is how; tests may replace it.
type Tools struct {
	Run func(stdin []byte, name string, args ...string) (stdout, stderr []byte, err error)

	once sync.Once
	dir  string
	err  error
}

func (t *Tools) run(stdin []byte, name string, args ...string) ([]byte, []byte, error) {
	if t.Run != nil {
		return t.Run(stdin, name, args...)
	}
	cmd := exec.Command(name, args...)
	cmd.Stdin = bytes.NewReader(stdin)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	return out.Bytes(), errb.Bytes(), err
}

// scratch is one private directory, the same for every check of a run, so
// that relative paths in two versions of a file resolve alike.
func (t *Tools) scratch() (string, error) {
	t.once.Do(func() { t.dir, t.err = os.MkdirTemp("", "fleetmgr-nix-") })
	return t.dir, t.err
}

// Close removes the scratch directory.
func (t *Tools) Close() {
	if t.dir != "" {
		_ = os.RemoveAll(t.dir)
	}
}

// NixError is Nix refusing a file, with its own message.
type NixError struct {
	File    string
	Message string
}

func (e *NixError) Error() string {
	return e.File + ": Nix cannot read it: " + e.Message
}

// NixParseFile is Nix's reading of a file where it is.
func (t *Tools) NixParseFile(path string) (string, error) {
	out, errb, err := t.run(nil, "nix-instantiate", "--parse", path)
	if err != nil {
		return "", &NixError{File: path, Message: nixMessage(errb, err)}
	}
	return string(out), nil
}

// nixParse is Nix's reading of src, in the scratch directory.
func (t *Tools) nixParse(name string, src []byte) (string, error) {
	dir, err := t.scratch()
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, "file.nix")
	if err := os.WriteFile(p, src, 0o600); err != nil {
		return "", err
	}
	out, errb, err := t.run(nil, "nix-instantiate", "--parse", p)
	if err != nil {
		return "", &NixError{File: name, Message: nixMessage(errb, err)}
	}
	return string(out), nil
}

func nixMessage(stderr []byte, err error) string {
	m := strings.TrimSpace(string(stderr))
	if m == "" {
		return err.Error()
	}
	return strings.ReplaceAll(m, "\n", "\n  ")
}

// Format is src as nixfmt lays it out.
func (t *Tools) Format(name string, src []byte) ([]byte, error) {
	out, errb, err := t.run(src, "nixfmt", "--filename", name)
	if err != nil {
		return nil, fmt.Errorf("%s: nixfmt: %s", name, nixMessage(errb, err))
	}
	return out, nil
}

// Read checks a file before fleetmgr works on it, and parses it:
//   - Nix must read it (its message otherwise);
//   - fleetmgr's parser must read it all;
//   - Nix must read the file with brackets added where the parser groups
//     expressions exactly as it reads the file itself, so the two agree on
//     every grouping;
//   - every path literal must be one Nix reads as a path (a//b is not).
//
// A disagreement is a refusal: a parser mistake cannot become a wrong edit.
func (t *Tools) Read(name string, src []byte) (*File, error) {
	want, err := t.nixParse(name, src)
	if err != nil {
		return nil, err
	}
	f, err := Parse(src)
	if err != nil {
		return nil, fmt.Errorf("%s: %w; change it by hand", name, err)
	}
	if err := t.agree(name, f, want); err != nil {
		return nil, err
	}
	return f, nil
}

// ErrDisagree is fleetmgr's parser reading a file differently from Nix.
var ErrDisagree = errors.New("fleetmgr's parser and Nix read it differently")

func (t *Tools) agree(name string, f *File, want string) error {
	if bad, ok := badPath(f.Root()); ok {
		return fmt.Errorf("%s:%d: %w (the path %s); change it by hand", name, bad.Line(), ErrDisagree, bad.Text())
	}
	got, err := t.nixParse(name, Bracket(f))
	if err != nil || got != want {
		return fmt.Errorf("%s: %w; change it by hand", name, ErrDisagree)
	}
	return nil
}

// badPath is a path literal Nix would not read as one: tree-sitter-nix
// reads a//b as a path, Nix as a // b.
func badPath(n Node) (Node, bool) {
	switch n.Kind() {
	case "path_expression", "hpath_expression":
		for _, c := range n.Children() {
			if c.Kind() == "path_fragment" && strings.Contains(c.Text(), "//") {
				return n, true
			}
		}
		if IsLiteral(n) && !pathRe.MatchString(n.Text()) {
			return n, true
		}
		return Node{}, false
	}
	for _, c := range n.Children() {
		if bad, ok := badPath(c); ok {
			return bad, true
		}
	}
	return Node{}, false
}

// groupKinds are the expressions whose grouping Bracket makes explicit.
var groupKinds = map[string]bool{
	"binary_expression": true, "unary_expression": true, "apply_expression": true,
	"select_expression": true, "has_attr_expression": true, "function_expression": true,
	"let_expression": true, "with_expression": true, "assert_expression": true,
	"if_expression": true,
}

// Bracket is the file with brackets around every expression of groupKinds,
// as the parser groups it, from its first token to its last.
func Bracket(f *File) []byte {
	type span struct{ s, e int }
	var spans []span
	var walk func(n Node)
	walk = func(n Node) {
		if groupKinds[n.Kind()] {
			s, ok1 := firstToken(n)
			e, ok2 := lastToken(n)
			if ok1 && ok2 && e > s {
				spans = append(spans, span{s, e})
			}
		}
		for _, c := range n.Children() {
			walk(c)
		}
	}
	walk(f.Root())
	opens := append([]span(nil), spans...)
	closes := append([]span(nil), spans...)
	sort.SliceStable(opens, func(i, j int) bool {
		if opens[i].s != opens[j].s {
			return opens[i].s < opens[j].s
		}
		return opens[i].e > opens[j].e
	})
	sort.SliceStable(closes, func(i, j int) bool {
		if closes[i].e != closes[j].e {
			return closes[i].e < closes[j].e
		}
		return closes[i].s > closes[j].s
	})
	src := f.Src
	out := make([]byte, 0, len(src)+2*len(spans))
	pos, oi, ci := 0, 0, 0
	for oi < len(opens) || ci < len(closes) {
		var next int
		isClose := false
		switch {
		case oi >= len(opens):
			next, isClose = closes[ci].e, true
		case ci >= len(closes):
			next = opens[oi].s
		case closes[ci].e <= opens[oi].s:
			next, isClose = closes[ci].e, true
		default:
			next = opens[oi].s
		}
		out = append(out, src[pos:next]...)
		pos = next
		if isClose {
			out = append(out, ')')
			ci++
		} else {
			out = append(out, '(')
			oi++
		}
	}
	return append(out, src[pos:]...)
}

func firstToken(n Node) (int, bool) {
	kids := n.Children()
	if len(kids) == 0 {
		if n.Kind() == "comment" || n.End() == n.Start() {
			return 0, false
		}
		return n.Start(), true
	}
	for _, c := range kids {
		if s, ok := firstToken(c); ok {
			return s, true
		}
	}
	return 0, false
}

func lastToken(n Node) (int, bool) {
	kids := n.Children()
	if len(kids) == 0 {
		if n.Kind() == "comment" || n.End() == n.Start() {
			return 0, false
		}
		return n.End(), true
	}
	for i := len(kids) - 1; i >= 0; i-- {
		if e, ok := lastToken(kids[i]); ok {
			return e, true
		}
	}
	return 0, false
}

// Finish lays out a changed file with nixfmt and checks the result:
//   - Nix reads the laid-out file exactly as the changed one, so nixfmt
//     changed no meaning;
//   - laying it out again changes nothing;
//   - fleetmgr's parser still agrees with Nix on it.
func (t *Tools) Finish(name string, changed []byte) ([]byte, error) {
	want, err := t.nixParse(name, changed)
	if err != nil {
		return nil, fmt.Errorf("the change would break the file: %w", err)
	}
	out, err := t.Format(name, changed)
	if err != nil {
		return nil, err
	}
	got, err := t.nixParse(name, out)
	if err != nil || got != want {
		return nil, fmt.Errorf("%s: nixfmt changed what the file means; nothing is written", name)
	}
	again, err := t.Format(name, out)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(again, out) {
		return nil, fmt.Errorf("%s: nixfmt lays the file out differently a second time; nothing is written", name)
	}
	f, err := Parse(out)
	if err != nil {
		return nil, fmt.Errorf("%s: %w after the change", name, err)
	}
	if err := t.agree(name, f, got); err != nil {
		return nil, err
	}
	return out, nil
}

// Formatted says whether src is as nixfmt lays it out.
func (t *Tools) Formatted(name string, src []byte) (bool, error) {
	out, err := t.Format(name, src)
	if err != nil {
		return false, err
	}
	return bytes.Equal(out, src), nil
}
