package nixedit

import (
	"errors"
	"strings"
)

// SpotKind says how a spot defines the path looked for.
type SpotKind int

const (
	// Exact: a binding of the path itself; Value is what it is set to.
	Exact SpotKind = iota
	// Inside: a binding of something inside the path, such as
	// sops.secrets."x".mode for sops.secrets."x".
	Inside
	// Opaque: the path may be defined by an expression the scan does not
	// follow, such as conf.host = common; or inherit (x) conf;.
	Opaque
)

// Spot is one place in a file that defines a path, or may.
type Spot struct {
	Kind    SpotKind
	Binding Node      // the binding (or inherit) that holds it
	Value   Node      // Exact: the bound value; Opaque: the expression not followed
	Under   []Wrapper // the wrappers around the binding, outermost first
	Rest    []string  // Opaque: the part of the path inside Value
}

// Line is the spot's first line.
func (self Spot) Line() int { return self.Binding.Line() }

// root is where a module's settings are: the body of a module function and
// its lets; in a module that has options or config, the settings are under
// config, so the paths looked for there start with it (prefix).
func (self *File) root() (n Node, under []Wrapper, prefix []string) {
	n = self.Root().Field("expression")
	for {
		n = n.Unparen()
		switch n.Kind() {
		case "function_expression":
			n = n.Field("body")
			continue
		case "let_expression":
			n = n.Field("body")
			continue
		case "with_expression":
			under = append(under, Wrapper{Name: "with", Node: n, Arg: n.Field("environment").Text()})
			n = n.Field("body")
			continue
		}
		break
	}
	if n.Kind() == "attrset_expression" {
		for _, b := range bindings(n) {
			if b.Kind() != "binding" {
				continue
			}
			names, ok := AttrNames(b.Field("attrpath"))
			if ok && (names[0] == "options" || names[0] == "config") {
				return n, under, []string{"config"}
			}
		}
	}
	return n, under, nil
}

// Find is every spot in the file that defines path or something inside it,
// or may (Opaque). The scan follows attribute sets, lets, with, and the
// lib functions mkIf, mkMerge, mkDefault, mkForce, mkOverride, mkBefore,
// mkAfter and mkOrder; anything else that could hold the path is an Opaque
// spot.
func (self *File) Find(path []string) []Spot {
	root, under, pre := self.root()
	if !root.Valid() {
		return nil
	}
	var out []Spot
	self.walk(root, append(append([]string(nil), pre...), path...), under, Node{}, &out)
	return out
}

func (self *File) walk(n Node, path []string, under []Wrapper, binding Node, out *[]Spot) {
	n = n.Unparen()
	opaque := func() {
		b := binding
		if !b.Valid() {
			b = n
		}
		*out = append(*out, Spot{Kind: Opaque, Binding: b, Value: n, Under: copyW(under), Rest: path})
	}
	switch n.Kind() {
	case "attrset_expression", "rec_attrset_expression":
		for _, b := range bindings(n) {
			self.walkBinding(b, path, under, out)
		}
	case "let_expression":
		self.walk(n.Field("body"), path, under, binding, out)
	case "with_expression":
		w := Wrapper{Name: "with", Node: n, Arg: n.Field("environment").Text()}
		self.walk(n.Field("body"), path, append(copyW(under), w), binding, out)
	case "apply_expression":
		w, inner, ok := wrapped(n)
		if !ok {
			opaque()
			return
		}
		u := append(copyW(under), w)
		if w.Name == "mkMerge" {
			list := inner.Unparen()
			if list.Kind() != "list_expression" {
				opaque()
				return
			}
			for _, e := range list.Fields("element") {
				self.walk(e, path, u, binding, out)
			}
			return
		}
		self.walk(inner, path, u, binding, out)
	default:
		opaque()
	}
}

func (self *File) walkBinding(b Node, path []string, under []Wrapper, out *[]Spot) {
	switch b.Kind() {
	case "inherit", "inherit_from":
		for _, a := range b.Field("attrs").Fields("attr") {
			if name, ok := attrName(a); ok && name == path[0] {
				*out = append(*out, Spot{Kind: Opaque, Binding: b, Value: b, Under: copyW(under), Rest: path})
			}
		}
		return
	case "binding":
	default:
		return
	}
	names, ok := AttrNames(b.Field("attrpath"))
	if !ok {
		// An interpolated name could be anything, the path among them.
		*out = append(*out, Spot{Kind: Opaque, Binding: b, Value: b.Field("expression"), Under: copyW(under), Rest: path})
		return
	}
	n := len(names)
	if len(path) < n {
		n = len(path)
	}
	for i := 0; i < n; i++ {
		if names[i] != path[i] {
			return
		}
	}
	v := b.Field("expression")
	switch {
	case len(names) == len(path):
		*out = append(*out, Spot{Kind: Exact, Binding: b, Value: v, Under: copyW(under)})
	case len(names) > len(path):
		*out = append(*out, Spot{Kind: Inside, Binding: b, Value: v, Under: copyW(under)})
	default:
		self.walk(v, path[len(names):], under, b, out)
	}
}

func copyW(ws []Wrapper) []Wrapper { return append([]Wrapper(nil), ws...) }

// Imports are the paths a module imports by a literal path, as written
// (./previous/configuration.nix): those the scan of a host's folder follows.
func (self *File) Imports() []string {
	root := self.Root().Field("expression")
	for {
		root = root.Unparen()
		if root.Kind() == "function_expression" || root.Kind() == "let_expression" || root.Kind() == "with_expression" {
			root = root.Field("body")
			continue
		}
		break
	}
	if root.Kind() != "attrset_expression" {
		return nil
	}
	var out []string
	for _, b := range bindings(root) {
		if b.Kind() != "binding" {
			continue
		}
		names, ok := AttrNames(b.Field("attrpath"))
		if !ok || len(names) != 1 || names[0] != "imports" {
			continue
		}
		list := b.Field("expression").Unparen()
		if list.Kind() != "list_expression" {
			continue
		}
		for _, e := range list.Fields("element") {
			e = e.Unparen()
			if e.Kind() == "path_expression" && IsLiteral(e) {
				out = append(out, e.Text())
			}
		}
	}
	return out
}

// ErrNoPlace is a file fleetmgr cannot add a binding to: its settings are
// not a plain attribute set (a lib.mkIf, a lib.mkMerge or a call).
var ErrNoPlace = errors.New("its settings are not a plain attribute set fleetmgr can add to")

// insertionSet is the attribute set a binding of path goes into: the
// deepest plain set, from the module's own, that a binding of a part of the
// path holds; with the part of the path still to write in it.
func (self *File) insertionSet(path []string) (set Node, rest []string, err error) {
	root, _, pre := self.root()
	root = root.Unparen()
	if root.Kind() != "attrset_expression" {
		return Node{}, nil, ErrNoPlace
	}
	set, rest = root, append(append([]string(nil), pre...), path...)
	for {
		next, consumed := Node{}, 0
		for _, b := range bindings(set) {
			if b.Kind() != "binding" {
				continue
			}
			names, ok := AttrNames(b.Field("attrpath"))
			if !ok || len(names) >= len(rest) || !prefix(names, rest) {
				continue
			}
			v := b.Field("expression").Unparen()
			if v.Kind() != "attrset_expression" {
				continue
			}
			if len(names) > consumed {
				next, consumed = v, len(names)
			}
		}
		if consumed == 0 {
			return set, rest, nil
		}
		set, rest = next, rest[consumed:]
	}
}

func prefix(p, of []string) bool {
	if len(p) > len(of) {
		return false
	}
	for i := range p {
		if p[i] != of[i] {
			return false
		}
	}
	return true
}

// PathString is a path as Nix writes it: conf.host.name, with names that
// need it quoted: sops.secrets."wifi/home".
func PathString(path []string) string { return AttrPath(path) }

// SplitPath splits an option path written as Nix writes it, quotes and all:
// sops.secrets."wifi/home" is ["sops" "secrets" "wifi/home"].
func SplitPath(s string) ([]string, error) {
	var out []string
	for len(s) > 0 {
		if s[0] == '"' {
			end := strings.IndexByte(s[1:], '"')
			if end < 0 {
				return nil, errors.New("an unclosed quote in " + s)
			}
			out = append(out, s[1:1+end])
			s = s[2+end:]
		} else {
			end := strings.IndexByte(s, '.')
			if end < 0 {
				end = len(s)
			}
			if end == 0 {
				return nil, errors.New("an empty name in the path")
			}
			out = append(out, s[:end])
			s = s[end:]
		}
		if len(s) > 0 {
			if s[0] != '.' {
				return nil, errors.New("a path's names are joined by dots")
			}
			s = s[1:]
			if len(s) == 0 {
				return nil, errors.New("a path ends in a dot")
			}
		}
	}
	if len(out) == 0 {
		return nil, errors.New("an empty path")
	}
	return out, nil
}
