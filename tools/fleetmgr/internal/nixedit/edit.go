package nixedit

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
)

// Edit replaces the bytes [Start, End) of a file with Text.
type Edit struct {
	Start, End int
	Text       string
}

// Apply makes the edits, which must not overlap.
func Apply(src []byte, edits ...Edit) ([]byte, error) {
	es := append([]Edit(nil), edits...)
	sort.Slice(es, func(i, j int) bool { return es[i].Start < es[j].Start })
	var out []byte
	pos := 0
	for _, e := range es {
		if e.Start < pos || e.End < e.Start || e.End > len(src) {
			return nil, errors.New("nixedit: edits overlap or fall outside the file")
		}
		out = append(out, src[pos:e.Start]...)
		out = append(out, e.Text...)
		pos = e.End
	}
	return append(out, src[pos:]...), nil
}

// ErrNotEditable is a spot whose value fleetmgr does not change in place:
// not a value written out in full.
var ErrNotEditable = errors.New("its value is not written out in full")

// SetValue replaces the value at an Exact spot with text, keeping any
// mkDefault, mkForce, mkOverride or mkIf around it. The value must be
// written out in full.
func SetValue(s Spot, text string) (Edit, error) {
	if s.Kind != Exact {
		return Edit{}, ErrNotEditable
	}
	inner, _ := Peel(s.Value)
	if !IsLiteral(inner) {
		return Edit{}, ErrNotEditable
	}
	return Edit{Start: inner.Start(), End: inner.End(), Text: text}, nil
}

// Insert adds path = value; (value already Nix text) to the file: into the
// deepest plain attribute set that a binding of a part of the path holds, or
// the module's own set, before its closing brace. nixfmt lays it out after.
func (f *File) Insert(path []string, valueText string) (Edit, error) {
	set, rest, err := f.insertionSet(path)
	if err != nil {
		return Edit{}, err
	}
	closing := set.Token("}")
	if !closing.Valid() {
		return Edit{}, ErrNoPlace
	}
	at := closing.Start()
	text := AttrPath(rest) + " = " + valueText + ";\n"
	// On a line of its own, before the brace, keeping the brace's indentation.
	ls := lineStart(f.Src, at)
	if blank(f.Src[ls:at]) {
		indent := string(f.Src[ls:at])
		return Edit{Start: ls, End: ls, Text: indent + "  " + text}, nil
	}
	return Edit{Start: at, End: at, Text: " " + strings.TrimRight(text, "\n") + " "}, nil
}

// RemoveBinding deletes a binding: its lines when it has them to itself,
// and the comment lines directly above it, which describe it.
func (f *File) RemoveBinding(b Node) Edit {
	start, end := b.Start(), b.End()
	ls := lineStart(f.Src, start)
	le := lineEnd(f.Src, end)
	if blank(f.Src[ls:start]) && blank(f.Src[end:le]) {
		start, end = ls, le
		for start > 0 {
			prev := lineStart(f.Src, start-1)
			line := strings.TrimSpace(string(f.Src[prev:start]))
			if !strings.HasPrefix(line, "#") {
				break
			}
			start = prev
		}
	}
	return Edit{Start: start, End: end}
}

// ListAppend adds an item (Nix text) at the end of a list written out.
func (f *File) ListAppend(list Node, itemText string) (Edit, error) {
	list = list.Unparen()
	if list.Kind() != "list_expression" {
		return Edit{}, ErrNotEditable
	}
	closing := list.Token("]")
	at := closing.Start()
	ls := lineStart(f.Src, at)
	if blank(f.Src[ls:at]) {
		indent := string(f.Src[ls:at])
		return Edit{Start: ls, End: ls, Text: indent + "  " + itemText + "\n"}, nil
	}
	return Edit{Start: at, End: at, Text: itemText + " "}, nil
}

// ListRemove deletes the list's elements equal to item, with the line each
// had to itself.
func (f *File) ListRemove(list Node, item any) ([]Edit, error) {
	list = list.Unparen()
	if list.Kind() != "list_expression" {
		return nil, ErrNotEditable
	}
	var edits []Edit
	for _, e := range list.Fields("element") {
		v, err := Decode(e)
		if err != nil {
			continue
		}
		if !reflect.DeepEqual(v, item) {
			continue
		}
		start, end := e.Start(), e.End()
		ls, le := lineStart(f.Src, start), lineEnd(f.Src, end)
		if blank(f.Src[ls:start]) && blank(f.Src[end:le]) {
			start, end = ls, le
		} else if end < len(f.Src) && f.Src[end] == ' ' {
			end++
		}
		edits = append(edits, Edit{Start: start, End: end})
	}
	if len(edits) > 0 && len(edits) == len(list.Fields("element")) {
		// Every item goes: an empty list, as nixfmt writes one.
		return []Edit{{Start: list.Start(), End: list.End(), Text: "[ ]"}}, nil
	}
	return edits, nil
}

// ListItems are the decoded elements of a list written out, with ok false
// when one is not written out in full.
func ListItems(list Node) (items []any, ok bool) {
	list = list.Unparen()
	if list.Kind() != "list_expression" {
		return nil, false
	}
	for _, e := range list.Fields("element") {
		v, err := Decode(e)
		if err != nil {
			return nil, false
		}
		items = append(items, v)
	}
	return items, true
}

// Describe is a spot as a person reads it: its line and its text, cut to
// one line.
func Describe(file string, s Spot) string {
	t := strings.TrimSpace(s.Binding.Text())
	if i := strings.IndexByte(t, '\n'); i >= 0 {
		t = strings.TrimSpace(t[:i]) + " …"
	}
	return fmt.Sprintf("%s:%d: %s", file, s.Line(), t)
}

// EnsureArg makes the module take name as an argument, as lib for an added
// lib.mkForce: added to its argument set when missing, or a head
// { name, ... }: put before a module that is a plain set. No edit when it
// has it already, or takes its arguments as one name (args: …), which
// fleetmgr does not change.
func (f *File) EnsureArg(name string) (Edit, bool, error) {
	top := f.Root().Field("expression").Unparen()
	switch top.Kind() {
	case "function_expression":
		formals := top.Field("formals")
		if !formals.Valid() {
			return Edit{}, false, ErrNoPlace
		}
		for _, fm := range formals.Fields("formal") {
			if fm.Field("name").Text() == name {
				return Edit{}, false, nil
			}
		}
		open := formals.Token("{")
		if !open.Valid() {
			return Edit{}, false, ErrNoPlace
		}
		return Edit{Start: open.End(), End: open.End(), Text: " " + name + ","}, true, nil
	case "attrset_expression", "rec_attrset_expression":
		return Edit{Start: top.Start(), End: top.Start(), Text: "{ " + name + ", ... }:\n"}, true, nil
	}
	return Edit{}, false, ErrNoPlace
}
