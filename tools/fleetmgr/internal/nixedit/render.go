package nixedit

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Entry is one binding of an attribute set: a path of names, its value, and
// a comment written above it.
type Entry struct {
	Key     []string
	Value   any
	Comment string
}

// Attrs is an attribute set, in the order its bindings are written.
type Attrs []Entry

// Set appends a binding; key is the path's names, such as "hardware", "disk"
// for hardware.disk = ….
func (self *Attrs) Set(value any, key ...string) *Attrs {
	*self = append(*self, Entry{Key: key, Value: value})
	return self
}

// Note appends a binding with a comment above it.
func (self *Attrs) Note(comment string, value any, key ...string) *Attrs {
	*self = append(*self, Entry{Key: key, Value: value, Comment: comment})
	return self
}

// Raw is Nix text written as it is: an expression the renderer does not
// build, such as lib.mkForce [ ].
type Raw string

// Override is a value under lib.mkForce.
type Override struct{ Value any }

var identRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_'-]*$`)

var keywords = map[string]bool{
	"if": true, "then": true, "else": true, "assert": true, "with": true,
	"let": true, "in": true, "rec": true, "inherit": true, "or": true,
}

// Attr is a name as an attribute: bare when Nix allows it, quoted otherwise.
func Attr(name string) string {
	if identRe.MatchString(name) && !keywords[name] {
		return name
	}
	return String(name)
}

// AttrPath is a path of names as an attribute path: hardware.disk,
// sops.secrets."wifi/home".
func AttrPath(path []string) string {
	parts := make([]string, len(path))
	for i, p := range path {
		parts[i] = Attr(p)
	}
	return strings.Join(parts, ".")
}

// String is s as a Nix string, escaped so that Nix reads exactly s: ", \,
// ${, and control characters.
func String(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			b.WriteString(`\"`)
		case c == '\\':
			b.WriteString(`\\`)
		case c == '$' && i+1 < len(s) && s[i+1] == '{':
			b.WriteString(`\$`)
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\t':
			b.WriteString(`\t`)
		case c == '\r':
			b.WriteString(`\r`)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

var pathRe = regexp.MustCompile(`^(\.{1,2}|~)?(/[a-zA-Z0-9._+-]+)+/?$|^[a-zA-Z0-9._+-]+(/[a-zA-Z0-9._+-]+)+/?$`)

// Render is v as Nix text: a string, bool, an int type, float64, nil, Path,
// Raw, Override, []any or another slice, map[string]V (in sorted order), or
// Attrs. A value it cannot write is a programming error, and panics.
func Render(v any) string {
	var b strings.Builder
	render(&b, v, "")
	return b.String()
}

func render(b *strings.Builder, v any, indent string) {
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case string:
		b.WriteString(String(x))
	case bool:
		b.WriteString(strconv.FormatBool(x))
	case int:
		b.WriteString(strconv.Itoa(x))
	case int64:
		b.WriteString(strconv.FormatInt(x, 10))
	case float64:
		s := strconv.FormatFloat(x, 'g', -1, 64)
		if !strings.ContainsAny(s, ".e") {
			s += ".0"
		}
		b.WriteString(s)
	case Path:
		if !pathRe.MatchString(string(x)) {
			panic(fmt.Sprintf("nixedit: %q is not a path Nix reads as one", string(x)))
		}
		b.WriteString(string(x))
	case Raw:
		b.WriteString(string(x))
	case Override:
		b.WriteString("lib.mkForce ")
		inner := Render(x.Value)
		if needsParens(x.Value) {
			inner = "(" + inner + ")"
		}
		b.WriteString(inner)
	case []string:
		items := make([]any, len(x))
		for i, s := range x {
			items[i] = s
		}
		render(b, items, indent)
	case []any:
		if len(x) == 0 {
			b.WriteString("[ ]")
			return
		}
		if len(x) == 1 {
			// One item stays on one line, as nixfmt keeps it; it lays out
			// more than one an item a line.
			if s := Render(x[0]); !strings.Contains(s, "\n") {
				if needsParens(x[0]) {
					s = "(" + s + ")"
				}
				b.WriteString("[ " + s + " ]")
				return
			}
		}
		b.WriteString("[\n")
		for _, e := range x {
			b.WriteString(indent + "  ")
			s := Render(e)
			if needsParens(e) {
				s = "(" + s + ")"
			}
			b.WriteString(reindent(s, indent+"  "))
			b.WriteString("\n")
		}
		b.WriteString(indent + "]")
	case map[string]string:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var a Attrs
		for _, k := range keys {
			a.Set(x[k], k)
		}
		render(b, a, indent)
	case Attrs:
		if len(x) == 0 {
			b.WriteString("{ }")
			return
		}
		b.WriteString("{\n")
		for _, e := range x {
			writeEntry(b, e, indent+"  ")
		}
		b.WriteString(indent + "}")
	default:
		panic(fmt.Sprintf("nixedit: no Nix for a %T", v))
	}
}

func writeEntry(b *strings.Builder, e Entry, indent string) {
	if e.Comment != "" {
		for _, l := range strings.Split(strings.TrimRight(e.Comment, "\n"), "\n") {
			b.WriteString(strings.TrimRight(indent+"# "+l, " ") + "\n")
		}
	}
	b.WriteString(indent + AttrPath(e.Key) + " = ")
	var vb strings.Builder
	render(&vb, e.Value, indent)
	b.WriteString(vb.String())
	b.WriteString(";\n")
}

// reindent indents every line of s after the first.
func reindent(s, indent string) string {
	return strings.ReplaceAll(s, "\n", "\n"+indent)
}

// needsParens says whether v, rendered, is an application that a list
// element or a function argument must bracket.
func needsParens(v any) bool {
	switch x := v.(type) {
	case Override:
		return true
	case Raw:
		return strings.ContainsAny(strings.TrimSpace(string(x)), " \n")
	}
	return false
}

// Binding is one binding as Nix text, for adding to a file: path = value;.
func Binding(path []string, v any) string {
	var b strings.Builder
	writeEntry(&b, Entry{Key: path, Value: v}, "")
	return b.String()
}

// Module is a whole module file: an optional comment at the top, the
// function head ({ ... }: or { lib, ... }: when the body uses lib), and the
// settings.
func Module(header string, body Attrs) string {
	var b strings.Builder
	if header != "" {
		for _, l := range strings.Split(strings.TrimRight(header, "\n"), "\n") {
			b.WriteString(strings.TrimRight("# "+l, " ") + "\n")
		}
	}
	head := "{ ... }:"
	if usesLib(body) {
		head = "{ lib, ... }:"
	}
	b.WriteString(head + "\n")
	render(&b, body, "")
	b.WriteString("\n")
	return b.String()
}

func usesLib(v any) bool {
	switch x := v.(type) {
	case Override:
		return true
	case Raw:
		return strings.Contains(string(x), "lib.")
	case []any:
		for _, e := range x {
			if usesLib(e) {
				return true
			}
		}
	case Attrs:
		for _, e := range x {
			if usesLib(e.Value) {
				return true
			}
		}
	}
	return false
}
