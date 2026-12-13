package nixedit

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Wrapper is a lib function around a definition: mkIf, mkMerge, mkDefault,
// mkForce, mkOverride, mkBefore, mkAfter or mkOrder, or a with.
type Wrapper struct {
	Name string // "mkIf", "mkForce", …, or "with"
	Node Node   // the whole application
	Arg  string // mkIf's condition or mkOverride's priority, as written
}

// Conditional says whether any wrapper makes the definition depend on a
// condition.
func Conditional(ws []Wrapper) bool {
	for _, w := range ws {
		if w.Name == "mkIf" {
			return true
		}
	}
	return false
}

// Priority is the module system's priority the wrappers give, innermost
// first as the module system applies it: 1000 for mkDefault, 50 for mkForce,
// mkOverride's own number, 100 for none.
func Priority(ws []Wrapper) int {
	for i := len(ws) - 1; i >= 0; i-- {
		switch ws[i].Name {
		case "mkDefault":
			return 1000
		case "mkForce":
			return 50
		case "mkOverride":
			if n, err := strconv.Atoi(ws[i].Arg); err == nil {
				return n
			}
			return -1
		}
	}
	return 100
}

// wrapperArity is how many arguments come before the wrapped value.
var wrapperArity = map[string]int{
	"mkIf": 1, "mkMerge": 0, "mkDefault": 0, "mkForce": 0, "mkOverride": 1,
	"mkBefore": 0, "mkAfter": 0, "mkOrder": 1, "mkOptionDefault": 0, "mkImageMediaOverride": 0,
}

// call splits an application into the function's name and its arguments:
// lib.mkIf c x is ("mkIf", [c x]). The name is the last part of a select on
// lib (lib.mkIf) or a bare name (mkIf, under with lib or inherit (lib) …);
// ok is false for anything else.
func call(n Node) (name string, args []Node, ok bool) {
	n = n.Unparen()
	for n.Kind() == "apply_expression" {
		args = append([]Node{n.Field("argument")}, args...)
		n = n.Field("function").Unparen()
	}
	if len(args) == 0 {
		return "", nil, false
	}
	switch n.Kind() {
	case "variable_expression":
		return n.Field("name").Text(), args, true
	case "select_expression":
		base := n.Field("expression").Unparen()
		names, okp := AttrNames(n.Field("attrpath"))
		if !okp || n.Field("default").Valid() {
			return "", nil, false
		}
		if base.Kind() == "variable_expression" && base.Field("name").Text() == "lib" && len(names) == 1 {
			return names[0], args, true
		}
		if base.Kind() == "variable_expression" && base.Field("name").Text() == "lib" && len(names) == 2 &&
			names[0] == "modules" {
			return names[1], args, true
		}
	}
	return "", nil, false
}

// wrapped is the wrapper n applies and the value inside it, when n is one
// of the lib functions around a definition with all its arguments.
func wrapped(n Node) (Wrapper, Node, bool) {
	name, args, ok := call(n)
	if !ok {
		return Wrapper{}, Node{}, false
	}
	arity, known := wrapperArity[name]
	if !known || len(args) != arity+1 {
		return Wrapper{}, Node{}, false
	}
	w := Wrapper{Name: name, Node: n.Unparen()}
	if arity == 1 {
		w.Arg = args[0].Text()
	}
	return w, args[arity], true
}

// Peel takes the value-level wrappers off a definition's value: for
// lib.mkForce "x" it gives the string and [mkForce]. mkMerge is not peeled:
// it holds several values.
func Peel(v Node) (Node, []Wrapper) {
	var ws []Wrapper
	for {
		v = v.Unparen()
		w, inner, ok := wrapped(v)
		if !ok || w.Name == "mkMerge" {
			return v, ws
		}
		ws = append(ws, w)
		v = inner
	}
}

// IsLiteral says whether n is a value written out in full: a string without
// interpolation, a number, true, false, null, a path without interpolation,
// or a list or attribute set of those (not rec, no inherit).
func IsLiteral(n Node) bool {
	n = n.Unparen()
	switch n.Kind() {
	case "integer_expression", "float_expression":
		return true
	case "unary_expression":
		a := n.Field("argument").Unparen()
		return n.Token("-").Valid() && (a.Kind() == "integer_expression" || a.Kind() == "float_expression")
	case "variable_expression":
		switch n.Field("name").Text() {
		case "true", "false", "null":
			return true
		}
		return false
	case "string_expression", "indented_string_expression":
		return n.Child("interpolation").Valid() == false
	case "path_expression", "hpath_expression":
		return !n.Child("interpolation").Valid()
	case "list_expression":
		for _, e := range n.Fields("element") {
			if !IsLiteral(e) {
				return false
			}
		}
		return true
	case "attrset_expression":
		for _, b := range bindings(n) {
			if b.Kind() != "binding" {
				return false
			}
			if _, ok := AttrNames(b.Field("attrpath")); !ok {
				return false
			}
			if !IsLiteral(b.Field("expression")) {
				return false
			}
		}
		return true
	}
	return false
}

// Path is a Nix path literal, kept as written: ../../fleet/allowed_signers.
type Path string

// ErrNotLiteral is a value that is not written out in full.
var ErrNotLiteral = errors.New("not a value written out in full")

// Decode is the value of a literal: a string, int64, float64, bool, nil,
// Path, []any, or Attrs.
func Decode(n Node) (any, error) {
	n = n.Unparen()
	switch n.Kind() {
	case "integer_expression":
		return strconv.ParseInt(n.Text(), 10, 64)
	case "float_expression":
		return strconv.ParseFloat(n.Text(), 64)
	case "unary_expression":
		if !IsLiteral(n) {
			return nil, ErrNotLiteral
		}
		v, err := Decode(n.Field("argument"))
		switch x := v.(type) {
		case int64:
			return -x, err
		case float64:
			return -x, err
		}
		return nil, ErrNotLiteral
	case "variable_expression":
		switch n.Field("name").Text() {
		case "true":
			return true, nil
		case "false":
			return false, nil
		case "null":
			return nil, nil
		}
	case "string_expression":
		return decodeString(n)
	case "indented_string_expression":
		return decodeIndented(n)
	case "path_expression", "hpath_expression":
		if !IsLiteral(n) {
			return nil, ErrNotLiteral
		}
		return Path(n.Text()), nil
	case "list_expression":
		out := []any{}
		for _, e := range n.Fields("element") {
			v, err := Decode(e)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case "attrset_expression":
		if !IsLiteral(n) {
			return nil, ErrNotLiteral
		}
		out := Attrs{}
		for _, b := range bindings(n) {
			names, _ := AttrNames(b.Field("attrpath"))
			v, err := Decode(b.Field("expression"))
			if err != nil {
				return nil, err
			}
			out = append(out, Entry{Key: names, Value: v})
		}
		return out, nil
	}
	return nil, ErrNotLiteral
}

// decodeString is a "…" string's value, refusing one with interpolation.
func decodeString(n Node) (string, error) {
	var b strings.Builder
	for _, c := range n.Children() {
		switch c.Kind() {
		case "string_fragment":
			b.WriteString(c.Text())
		case "escape_sequence":
			t := c.Text()
			if len(t) != 2 {
				return "", fmt.Errorf("an escape %q fleetmgr does not read", t)
			}
			switch t[1] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			default:
				b.WriteByte(t[1])
			}
		case "dollar_escape":
			// "\${" comes as a dollar_escape "\" and the fragments "$" and "{…".
		case "interpolation":
			return "", ErrNotLiteral
		case "comment":
		default:
			if c.Named() {
				return "", ErrNotLiteral
			}
		}
	}
	return b.String(), nil
}

// decodeIndented is a ”…” string's value: its lines with their common
// indentation taken off, as Nix does. Only strings without interpolation or
// escapes are read; others are not values fleetmgr writes.
func decodeIndented(n Node) (string, error) {
	var raw strings.Builder
	for _, c := range n.Children() {
		switch c.Kind() {
		case "string_fragment":
			raw.WriteString(c.Text())
		case "comment":
		default:
			if c.Named() {
				return "", ErrNotLiteral
			}
		}
	}
	lines := strings.Split(raw.String(), "\n")
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	indent := -1
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		k := len(l) - len(strings.TrimLeft(l, " "))
		if indent < 0 || k < indent {
			indent = k
		}
	}
	if indent < 0 {
		indent = 0
	}
	for i, l := range lines {
		if len(l) >= indent {
			lines[i] = l[indent:]
		} else {
			lines[i] = strings.TrimLeft(l, " ")
		}
	}
	out := strings.Join(lines, "\n")
	if last := len(lines) - 1; last >= 0 && strings.TrimSpace(lines[last]) == "" {
		out = strings.Join(lines[:last], "\n") + "\n"
	}
	return out, nil
}

// bindings are the bindings, inherits included, of an attribute set or a
// let's binding set.
func bindings(set Node) []Node {
	bs := set.Child("binding_set")
	if !bs.Valid() {
		return nil
	}
	return bs.Fields("binding")
}
