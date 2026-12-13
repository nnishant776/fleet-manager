// Package nixedit reads and changes Nix files the way fleetmgr writes them:
// it finds where a setting is defined in a module, changes only that value's
// bytes or adds one binding, renders values as Nix text, and checks every
// result against Nix itself.
//
// The parser is tree-sitter-nix on gotreesitter, a pure-Go tree-sitter
// runtime, built with only the Nix grammar: every build passes
// -tags grammar_subset,grammar_subset_nix (package.nix's tags, GOFLAGS in CI;
// TestSubsetBuild fails without them). Nothing outside parse.go knows which
// parser is underneath. Because a parser can be wrong where Nix is not, every file is
// checked against nix-instantiate --parse before and after a change
// (check.go): a parser mistake can make fleetmgr refuse, never write a wrong
// file.
package nixedit

import (
	"errors"
	"fmt"
	"strings"

	ts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars/nix"
)

var lang = nix.Language()

// File is a parsed Nix file.
type File struct {
	Src  []byte
	tree *ts.Tree
}

// ErrUnreadable is a file the parser cannot read, though Nix may: a syntax
// it does not know, such as the pipe operators.
var ErrUnreadable = errors.New("fleetmgr's Nix parser cannot read it")

// Parse parses src. A tree with an error or a missing token is refused:
// fleetmgr works only on files it reads completely.
func Parse(src []byte) (*File, error) {
	p := ts.NewParser(lang)
	t, err := p.ParseStrict(src)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreadable, err)
	}
	if t == nil || t.RootNode() == nil {
		return nil, ErrUnreadable
	}
	f := &File{Src: src, tree: t}
	if bad, ok := f.firstError(f.Root()); ok {
		return nil, fmt.Errorf("%w: line %d", ErrUnreadable, bad.Line())
	}
	return f, nil
}

func (f *File) firstError(n Node) (Node, bool) {
	if n.n.IsError() || n.n.IsMissing() {
		return n, true
	}
	for _, c := range n.Children() {
		if bad, ok := f.firstError(c); ok {
			return bad, true
		}
	}
	return Node{}, false
}

// Root is the file's top node (source_code).
func (f *File) Root() Node { return Node{f: f, n: f.tree.RootNode()} }

// Node is one node of a parsed file.
type Node struct {
	f *File
	n *ts.Node
}

// Valid says whether n is a node at all; a missing field gives one that is not.
func (n Node) Valid() bool { return n.n != nil }

// Kind is the grammar's name for the node, such as binding or string_expression.
func (n Node) Kind() string {
	if n.n == nil {
		return ""
	}
	return n.n.Type(lang)
}

// Start and End are the node's byte offsets in the file.
func (n Node) Start() int { return int(n.n.StartByte()) }
func (n Node) End() int   { return int(n.n.EndByte()) }

// Text is the node's source text.
func (n Node) Text() string { return string(n.f.Src[n.Start():n.End()]) }

// Line is the node's first line, counting from 1.
func (n Node) Line() int { return int(n.n.StartPoint().Row) + 1 }

// Named says whether the node is a named node of the grammar, not a token
// such as "{" or ";".
func (n Node) Named() bool { return n.n.IsNamed() }

// Children are every child node, tokens and comments included.
func (n Node) Children() []Node {
	if n.n == nil {
		return nil
	}
	kids := n.n.Children()
	out := make([]Node, len(kids))
	for i, c := range kids {
		out[i] = Node{f: n.f, n: c}
	}
	return out
}

// Field is the first child under the grammar's field name, or an invalid Node.
func (n Node) Field(name string) Node {
	for _, c := range n.Fields(name) {
		return c
	}
	return Node{}
}

// Fields are every child under the grammar's field name.
func (n Node) Fields(name string) []Node {
	if n.n == nil {
		return nil
	}
	var out []Node
	for i, c := range n.n.Children() {
		if n.n.FieldNameForChild(i, lang) == name {
			out = append(out, Node{f: n.f, n: c})
		}
	}
	return out
}

// Child is the first named child of the given kind, or an invalid Node.
func (n Node) Child(kind string) Node {
	for _, c := range n.Children() {
		if c.Kind() == kind {
			return c
		}
	}
	return Node{}
}

// Token is the first unnamed child whose text is tok, such as "}" or "]".
func (n Node) Token(tok string) Node {
	for _, c := range n.Children() {
		if !c.Named() && c.Text() == tok {
			return c
		}
	}
	return Node{}
}

// Unparen is n with any brackets around it taken off.
func (n Node) Unparen() Node {
	for n.Kind() == "parenthesized_expression" {
		n = n.Field("expression")
	}
	return n
}

// AttrNames are the names of an attrpath, such as ["conf" "host" "name"] for
// conf.host.name, with ok false when one is not a plain name or a string
// without interpolation (an interpolated or computed name).
func AttrNames(attrpath Node) (names []string, ok bool) {
	for _, a := range attrpath.Fields("attr") {
		s, isLit := attrName(a)
		if !isLit {
			return nil, false
		}
		names = append(names, s)
	}
	return names, len(names) > 0
}

func attrName(a Node) (string, bool) {
	switch a.Kind() {
	case "identifier":
		return a.Text(), true
	case "string_expression":
		v, err := decodeString(a)
		if err != nil {
			return "", false
		}
		return v, true
	}
	return "", false
}

// lineStart is the offset of the start of the line holding offset i.
func lineStart(src []byte, i int) int {
	for i > 0 && src[i-1] != '\n' {
		i--
	}
	return i
}

// lineEnd is the offset just past the newline ending the line holding i, or
// the end of src.
func lineEnd(src []byte, i int) int {
	for i < len(src) && src[i] != '\n' {
		i++
	}
	if i < len(src) {
		i++
	}
	return i
}

func blank(b []byte) bool { return strings.TrimSpace(string(b)) == "" }
