package flows

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/nixedit"
)

// hostNix is one host's folder of Nix files, as fleetmgr reads and changes
// it. It reads every file mkHost loads, and the files those import from
// inside the folder. A setting is changed where the folder defines it; one
// it does not define yet goes into the file for its kind (fileFor). A
// conflict asks before it writes a lib.mkForce. Every write is checked:
// Nix reads each file, the parser agrees with Nix, nixfmt changes no
// meaning, the evaluated host has the value asked for from the file
// changed, the host still evaluates, and its way in stays.
type hostNix struct {
	flake string // the checkout
	host  string
	dir   string // the host's folder, relative to the checkout
	attr  string // nixosConfigurations or darwinConfigurations
	tools *nixedit.Tools

	paths   []string          // the files read, relative to the checkout
	orig    map[string][]byte // as they were; absent for a file being made
	cur     map[string][]byte // as they will be
	fmtd    map[string][]byte // a file nixfmt lays out differently, laid out (a commit of its own first)
	reqs    []editReq         // what was asked, for the checks once written
	notes   []string          // one line per change, for the screen and the commit
	newHost bool              // the folder is being made: no way in to keep yet
	before  *accessFacts
	written bool
}

// fileFor is the file a setting the folder does not define yet goes in.
func fileFor(p []string) string {
	switch {
	case p[0] == "conf":
		return "conf.nix"
	case len(p) >= 2 && p[0] == "sops" && p[1] == "secrets":
		return "secrets.nix"
	case len(p) >= 2 && (p[0] == "boot" && p[1] == "loader" || p[0] == "hardware" || p[0] == "fileSystems" || p[0] == "swapDevices"):
		return "hardware.nix"
	}
	return "custom.nix"
}

// fileHeaders are the first lines of a file fleetmgr makes for a setting.
var fileHeaders = map[string]string{
	"conf.nix":     "%s's settings of the fleet's options (conf.*).",
	"secrets.nix":  "The secrets %s decrypts, each from its file in the secrets repository.",
	"hardware.nix": "%s's hardware settings.",
	"custom.nix":   "Settings fleetmgr added for %s.",
}

// openHostNix reads the host's folder. A file with changes not committed
// is refused: a commit would take them too.
func openHostNix(x *engine.Ctx, host, dir string) (*hostNix, error) {
	return readHostNix(x, host, dir, false)
}

// openNewHostNix reads the folder of a host being made, written but not
// committed yet, and staged for the flake to see it: there is no way in to
// keep yet, and the files are fleetmgr's own.
func openNewHostNix(x *engine.Ctx, host, dir string) (*hostNix, error) {
	return readHostNix(x, host, dir, true)
}

func readHostNix(x *engine.Ctx, host, dir string, fresh bool) (*hostNix, error) {
	h := &hostNix{
		flake: x.Value("flake"), host: host, dir: dir, attr: "nixosConfigurations",
		tools: &nixedit.Tools{}, orig: map[string][]byte{}, cur: map[string][]byte{}, fmtd: map[string][]byte{},
		newHost: fresh,
	}
	if out, err := engine.Silently(x, nil, "nix", append(fleetNixFlags(), "eval", "--json", h.flake+"#darwinConfigurations", "--apply", "builtins.attrNames")...); err == nil {
		var names []string
		if json.Unmarshal([]byte(out), &names) == nil {
			for _, n := range names {
				if n == host {
					h.attr = "darwinConfigurations"
				}
			}
		}
	}
	abs := filepath.Join(h.flake, filepath.FromSlash(dir))
	entries, err := os.ReadDir(abs)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	var todo []string
	for _, e := range entries {
		if e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".nix") {
			todo = append(todo, path.Join(dir, e.Name()))
		}
	}
	sort.Strings(todo)
	seen := map[string]bool{}
	for len(todo) > 0 {
		rel := todo[0]
		todo = todo[1:]
		if seen[rel] {
			continue
		}
		seen[rel] = true
		src, err := os.ReadFile(filepath.Join(h.flake, filepath.FromSlash(rel)))
		if err != nil {
			return nil, err
		}
		f, err := h.tools.Read(rel, src)
		if err != nil {
			return nil, err
		}
		h.paths = append(h.paths, rel)
		h.orig[rel], h.cur[rel] = src, src
		for _, imp := range f.Imports() {
			p := path.Clean(path.Join(path.Dir(rel), imp))
			if !strings.HasPrefix(p, dir+"/") {
				continue
			}
			if st, err := os.Stat(filepath.Join(h.flake, filepath.FromSlash(p))); err == nil && st.IsDir() {
				p = path.Join(p, "default.nix")
			}
			todo = append(todo, p)
		}
	}
	if out, _ := engine.Silently(x, nil, "git", "-C", h.flake, "status", "--porcelain", "--", dir); out != "" && !fresh {
		return nil, fmt.Errorf("%s has changes that are not committed:\n%s\nCommit or undo them first: fleetmgr commits only its own", dir, out)
	}
	return h, nil
}

func fleetNixFlags() []string {
	return []string{"--extra-experimental-features", "nix-command flakes"}
}

// file is the current version of a file, parsed; nil when it does not exist
// (yet).
func (self *hostNix) file(rel string) (*nixedit.File, error) {
	src, ok := self.cur[rel]
	if !ok {
		return nil, nil
	}
	return nixedit.Parse(src)
}

// located is a spot in one of the folder's files.
type located struct {
	file string
	spot nixedit.Spot
}

func (self located) String() string { return nixedit.Describe(self.file, self.spot) }

// find is every spot in the folder for path.
func (self *hostNix) find(p []string) ([]located, error) {
	var out []located
	for _, rel := range self.paths {
		f, err := self.file(rel)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", rel, err)
		}
		if f == nil {
			continue
		}
		for _, s := range f.Find(p) {
			out = append(out, located{file: rel, spot: s})
		}
	}
	return out, nil
}

// editOp is what is asked of a setting.
type editOp int

const (
	opSet       editOp = iota // a single value
	opUnset                   // no definition in the folder
	opAdd                     // an item in a list
	opRemove                  // an item out of a list
	opDeclare                 // an entry of a set of entries, as sops.secrets."x" = { };
	opUndeclare               // no such entry in the folder
)

// editReq is one change asked for.
type editReq struct {
	op    editOp
	path  []string
	value any // opSet: the value; opAdd, opRemove: the item
	// file, set when the change was made: where it went.
	file string
	// forced: written under lib.mkForce, after a yes.
	forced bool
}

func (self editReq) describe() string {
	p := nixedit.PathString(self.path)
	switch self.op {
	case opSet:
		return p + " = " + oneLine(nixedit.Render(self.value))
	case opUnset:
		return p + " unset"
	case opAdd:
		return oneLine(nixedit.Render(self.value)) + " added to " + p
	case opRemove:
		return oneLine(nixedit.Render(self.value)) + " removed from " + p
	case opDeclare:
		return p + " declared"
	case opUndeclare:
		return p + " no longer declared"
	}
	return p
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// errConflict is a setting fleetmgr can only change with a lib.mkForce,
// which was not agreed to.
var errConflict = errors.New("conflict")

// Change makes one change in memory: in place where the folder defines the
// setting, or as a new definition in fileFor's file; a conflict asks
// whether to override it with lib.mkForce (the override input answers on
// the command line).
func (self *hostNix) Change(x *engine.Ctx, r editReq) error {
	infos, err := self.query(x, r.path)
	if err != nil {
		return err
	}
	return self.ChangeKnown(x, r, infos[0])
}

// ChangeKnown is Change, with what evaluating the host says of the option
// already known.
func (self *hostNix) ChangeKnown(x *engine.Ctx, r editReq, info optionInfo) error {
	if !info.Exists {
		return fmt.Errorf("%s has no option %s", self.host, nixedit.PathString(r.path))
	}
	if info.ReadOnly {
		return fmt.Errorf("%s is read-only: nothing sets it", nixedit.PathString(r.path))
	}
	spots, err := self.find(r.path)
	if err != nil {
		return err
	}
	return self.decide(x, r, info, spots)
}

func (self *hostNix) inFolder(file string) bool { return strings.HasPrefix(file, self.dir+"/") }

func (self *hostNix) outside(info optionInfo) []string {
	var out []string
	for _, f := range info.Files {
		if !self.inFolder(f) {
			out = append(out, f)
		}
	}
	return out
}

// priority is the module system's priority of a spot's definition.
func priority(s nixedit.Spot) int {
	_, ws := nixedit.Peel(s.Value)
	return nixedit.Priority(append(append([]nixedit.Wrapper(nil), s.Under...), ws...))
}

func conditional(s nixedit.Spot) (string, bool) {
	_, ws := nixedit.Peel(s.Value)
	for _, w := range append(append([]nixedit.Wrapper(nil), s.Under...), ws...) {
		if w.Name == "mkIf" {
			return w.Arg, true
		}
	}
	return "", false
}

func (self *hostNix) decide(x *engine.Ctx, r editReq, info optionInfo, spots []located) error {
	var exact, opaque []located
	for _, l := range spots {
		switch l.spot.Kind {
		case nixedit.Exact:
			exact = append(exact, l)
		case nixedit.Opaque:
			opaque = append(opaque, l)
		case nixedit.Inside:
			if r.op == opDeclare || r.op == opUndeclare || r.op == opUnset {
				exact = append(exact, l)
			} else {
				opaque = append(opaque, l)
			}
		}
	}
	switch r.op {
	case opSet:
		if len(info.Rest) > 0 {
			return self.decideSetEntry(x, r, info, exact, opaque)
		}
		return self.decideSet(x, r, info, exact, opaque)
	case opUnset, opUndeclare:
		return self.decideUnset(x, r, info, exact, opaque)
	case opAdd:
		return self.decideAdd(x, r, info, exact, opaque)
	case opRemove:
		return self.decideRemove(x, r, info, exact, opaque)
	case opDeclare:
		if len(exact) > 0 {
			x.UI.Skip(nixedit.PathString(r.path) + " is declared already: " + exact[0].String())
			return nil
		}
		if info.Entry {
			x.UI.Skip(nixedit.PathString(r.path) + " is declared already, outside " + self.dir + ": " + strings.Join(self.outside(info), ", "))
			return nil
		}
		if len(opaque) > 0 {
			return self.conflict(x, r, info, opaque, "it may be declared in a way fleetmgr does not follow")
		}
		return self.insert(r, fileFor(r.path), nixedit.Attrs{})
	}
	return nil
}

// decideSetEntry sets a whole entry of a set of entries, such as an
// account of conf.users.accounts: a new one goes into fileFor's file; one
// the folder defines as one plain set is replaced; any other is left to be
// changed by hand, since a lib.mkForce of one entry would not take the
// others' place.
func (self *hostNix) decideSetEntry(x *engine.Ctx, r editReq, info optionInfo, exact, opaque []located) error {
	p := nixedit.PathString(r.path)
	switch {
	case len(exact) == 0 && len(opaque) == 0 && !info.Entry:
		return self.insert(r, fileFor(r.path), r.value)
	case len(exact) == 1 && len(opaque) == 0 && exact[0].spot.Kind == nixedit.Exact && nixedit.IsLiteral(exact[0].spot.Value):
		l := exact[0]
		e, err := nixedit.SetValue(l.spot, nixedit.Render(r.value))
		if err != nil {
			return err
		}
		if changed, err := nixedit.Apply(self.cur[l.file], e); err == nil {
			if out, err := self.tools.Format(l.file, changed); err == nil && bytes.Equal(out, self.cur[l.file]) {
				x.UI.Skip(p + " is as asked already")
				return nil
			}
		}
		return self.apply(r, l.file, "", e)
	case len(exact) == 0 && len(opaque) == 0:
		return fmt.Errorf("%s is defined outside %s (%s): change it there", p, self.dir, strings.Join(self.outside(info), ", "))
	}
	return fmt.Errorf("%s is defined in a way fleetmgr does not change as a whole:\n%sChange it by hand", p, self.where(info, append(exact, opaque...)))
}

// sameValue says whether the evaluated value is v.
func sameValue(info optionInfo, v any) bool {
	if !info.HasValue {
		return false
	}
	return jsonEqual(info.Value, v)
}

func jsonEqual(raw json.RawMessage, v any) bool {
	want, err := json.Marshal(normalize(v))
	if err != nil {
		return false
	}
	var a, b any
	da := json.NewDecoder(bytes.NewReader(raw))
	da.UseNumber()
	db := json.NewDecoder(bytes.NewReader(want))
	db.UseNumber()
	if da.Decode(&a) != nil || db.Decode(&b) != nil {
		return false
	}
	return reflect.DeepEqual(a, b)
}

// normalize turns renderer values into what JSON gives back.
func normalize(v any) any {
	switch x := v.(type) {
	case []string:
		out := make([]any, len(x))
		for i, s := range x {
			out[i] = s
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = normalize(e)
		}
		return out
	}
	return v
}

func (self *hostNix) decideSet(x *engine.Ctx, r editReq, info optionInfo, exact, opaque []located) error {
	if len(exact) == 0 && len(opaque) == 0 && sameValue(info, r.value) {
		x.UI.Skip(nixedit.PathString(r.path) + " is " + oneLine(nixedit.Render(r.value)) + " already")
		return nil
	}
	// The winning definition, written out in full in the folder: changed in
	// place. Spots it beats already (a lower priority) do not matter.
	var win *located
	clean := true
	for i, l := range exact {
		inner, _ := nixedit.Peel(l.spot.Value)
		if priority(l.spot) == info.Prio && contains(info.Files, l.file) && nixedit.IsLiteral(inner) {
			if win != nil {
				clean = false
			}
			win = &exact[i]
		}
	}
	if win != nil && clean {
		for _, l := range append(append([]located(nil), exact...), opaque...) {
			if l.file == win.file && l.spot.Binding.Start() == win.spot.Binding.Start() {
				continue
			}
			if l.spot.Kind == nixedit.Opaque || priority(l.spot) <= info.Prio {
				clean = false
			}
		}
	}
	if win != nil && clean {
		if sameValue(info, r.value) {
			x.UI.Skip(nixedit.PathString(r.path) + " is " + oneLine(nixedit.Render(r.value)) + " already")
			return nil
		}
		e, err := nixedit.SetValue(win.spot, nixedit.Render(r.value))
		if err != nil {
			return err
		}
		note := ""
		if cond, ok := conditional(win.spot); ok {
			note = " (it applies only while " + oneLine(cond) + ")"
		}
		return self.apply(r, win.file, note, e)
	}
	if len(exact) == 0 && len(opaque) == 0 {
		switch {
		case info.Prio > 100 || !info.Defined:
			return self.insert(r, fileFor(r.path), r.value)
		default:
			return self.conflict(x, r, info, nil, "it is set outside "+self.dir+", where fleetmgr does not change it")
		}
	}
	return self.conflict(x, r, info, append(exact, opaque...), "fleetmgr cannot change it in place")
}

func (self *hostNix) decideUnset(x *engine.Ctx, r editReq, info optionInfo, exact, opaque []located) error {
	if len(opaque) > 0 {
		var lines []string
		for _, l := range opaque {
			lines = append(lines, "  "+l.String())
		}
		return fmt.Errorf("%s is defined in a way fleetmgr does not follow:\n%s\nChange it there by hand", nixedit.PathString(r.path), strings.Join(lines, "\n"))
	}
	if len(exact) == 0 {
		where := ""
		if out := self.outside(info); len(out) > 0 && (r.op == opUndeclare && info.Entry || r.op == opUnset && info.Prio <= 100) {
			return fmt.Errorf("%s is set outside %s, in %s: change it there by hand", nixedit.PathString(r.path), self.dir, strings.Join(out, ", "))
		}
		x.UI.Skip(nixedit.PathString(r.path) + " is not set in " + self.dir + where)
		return nil
	}
	byFile := map[string][]nixedit.Edit{}
	for _, l := range exact {
		f, err := self.file(l.file)
		if err != nil {
			return err
		}
		byFile[l.file] = append(byFile[l.file], f.RemoveBinding(l.spot.Binding))
	}
	for _, rel := range keysSorted(byFile) {
		if err := self.apply(r, rel, "", byFile[rel]...); err != nil {
			return err
		}
	}
	return nil
}

func (self *hostNix) listValue(info optionInfo) []any {
	var items []any
	if info.HasValue {
		dec := json.NewDecoder(bytes.NewReader(info.Value))
		dec.UseNumber()
		_ = dec.Decode(&items)
	}
	return items
}

func listHas(items []any, v any) bool {
	for _, it := range items {
		raw, _ := json.Marshal(it)
		if jsonEqual(raw, v) {
			return true
		}
	}
	return false
}

func (self *hostNix) decideAdd(x *engine.Ctx, r editReq, info optionInfo, exact, opaque []located) error {
	items := self.listValue(info)
	if listHas(items, r.value) {
		x.UI.Skip(oneLine(nixedit.Render(r.value)) + " is in " + nixedit.PathString(r.path) + " already")
		return nil
	}
	for _, l := range exact {
		inner, _ := nixedit.Peel(l.spot.Value)
		if inner.Kind() != "list_expression" || !nixedit.IsLiteral(inner) || priority(l.spot) != info.Prio {
			continue
		}
		f, err := self.file(l.file)
		if err != nil {
			return err
		}
		e, err := f.ListAppend(inner, nixedit.Render(r.value))
		if err != nil {
			return err
		}
		note := ""
		if cond, ok := conditional(l.spot); ok {
			note = " (it applies only while " + oneLine(cond) + ")"
		}
		return self.apply(r, l.file, note, e)
	}
	switch {
	case info.Prio == 100 || !info.Defined:
		// Lists merge: a definition of its own adds the item.
		return self.insert(r, fileFor(r.path), []any{r.value})
	case info.Prio > 100:
		// Only a default: a definition replaces it, so it keeps its items.
		full := append(append([]any(nil), items...), r.value)
		r2 := r
		return self.insertNote(r2, fileFor(r.path), full, " (with the default's items, which a definition of its own replaces)")
	}
	full := append(append([]any(nil), items...), r.value)
	return self.conflictList(x, r, info, append(exact, opaque...), full)
}

func (self *hostNix) decideRemove(x *engine.Ctx, r editReq, info optionInfo, exact, opaque []located) error {
	items := self.listValue(info)
	if info.HasValue && !listHas(items, r.value) {
		x.UI.Skip(oneLine(nixedit.Render(r.value)) + " is not in " + nixedit.PathString(r.path))
		return nil
	}
	removed := false
	for _, l := range exact {
		inner, _ := nixedit.Peel(l.spot.Value)
		if inner.Kind() != "list_expression" {
			continue
		}
		f, err := self.file(l.file)
		if err != nil {
			return err
		}
		edits, err := f.ListRemove(inner, decodeLike(r.value))
		if err != nil || len(edits) == 0 {
			continue
		}
		if err := self.apply(r, l.file, "", edits...); err != nil {
			return err
		}
		removed = true
	}
	if removed {
		return nil
	}
	var rest []any
	for _, it := range items {
		raw, _ := json.Marshal(it)
		if !jsonEqual(raw, r.value) {
			rest = append(rest, it)
		}
	}
	return self.conflictList(x, r, info, append(exact, opaque...), rest)
}

// decodeLike is a value as nixedit.Decode gives it back, to find it in a list.
func decodeLike(v any) any {
	switch x := v.(type) {
	case int:
		return int64(x)
	}
	return v
}

// conflict explains why a setting cannot be changed in place, and asks
// whether to override it with lib.mkForce.
func (self *hostNix) conflict(x *engine.Ctx, r editReq, info optionInfo, spots []located, why string) error {
	if info.Prio <= 50 {
		return fmt.Errorf("%s: %s, and it is forced already (lib.mkForce or stronger), which a lib.mkForce of fleetmgr's would only clash with.\n%sChange it there by hand",
			nixedit.PathString(r.path), why, self.where(info, spots))
	}
	if !self.agree(x, r, info, spots, why, "") {
		return fmt.Errorf("%w: %s: %s.\n%sChange it by hand, or run again with --override to write a lib.mkForce", errConflict, nixedit.PathString(r.path), why, self.where(info, spots))
	}
	return self.override(r, r.value)
}

func (self *hostNix) conflictList(x *engine.Ctx, r editReq, info optionInfo, spots []located, full []any) error {
	if info.Prio <= 50 {
		return fmt.Errorf("%s is forced already (lib.mkForce or stronger).\n%sChange it there by hand", nixedit.PathString(r.path), self.where(info, spots))
	}
	warn := "The whole list is then fixed at:\n  " + oneLine(nixedit.Render(full)) +
		"\nItems a module adds to it later are dropped on this host."
	if !self.agree(x, r, info, spots, "its items come from definitions fleetmgr does not change", warn) {
		return fmt.Errorf("%w: %s: its items come from definitions fleetmgr does not change.\n%sChange it by hand, or run again with --override to write a lib.mkForce of the whole list",
			errConflict, nixedit.PathString(r.path), self.where(info, spots))
	}
	if full == nil {
		full = []any{}
	}
	return self.override(r, full)
}

func (self *hostNix) where(info optionInfo, spots []located) string {
	var b strings.Builder
	for _, l := range spots {
		b.WriteString("  " + l.String() + "\n")
	}
	for _, f := range self.outside(info) {
		b.WriteString("  " + f + " (outside " + self.dir + ")\n")
	}
	return b.String()
}

// agree asks whether to write a lib.mkForce: yes when --override was given,
// else on a terminal, defaulting to no; never just because of --yes.
func (self *hostNix) agree(x *engine.Ctx, r editReq, info optionInfo, spots []located, why, warn string) bool {
	if x.Value("override") == "true" {
		return true
	}
	q := engine.Question{Prompt: "Override it with lib.mkForce?"}
	if x.Options.DryRun || !x.CanAsk(q) {
		return false
	}
	text := nixedit.PathString(r.path) + ": " + why + ".\n" + self.where(info, spots) +
		"An override, lib.mkForce in " + self.overrideFile(r.path) + ", takes its place; the lines above then do nothing."
	if warn != "" {
		text += "\n" + warn
	}
	x.UI.Text(text)
	ok, err := x.Agree(q)
	return err == nil && ok
}

// overrideFile is where an override goes: fileFor's file, unless it defines
// the setting itself (a second binding there would clash), then custom.nix.
func (self *hostNix) overrideFile(p []string) string {
	target := fileFor(p)
	if spots, _ := self.find(p); len(spots) > 0 {
		for _, l := range spots {
			if l.file == path.Join(self.dir, target) {
				return "custom.nix"
			}
		}
	}
	return target
}

func (self *hostNix) override(r editReq, v any) error {
	target := self.overrideFile(r.path)
	if spots, _ := self.find(r.path); target == "custom.nix" {
		for _, l := range spots {
			if l.file == path.Join(self.dir, target) {
				return fmt.Errorf("%s: both %s and custom.nix define it; change it by hand", nixedit.PathString(r.path), fileFor(r.path))
			}
		}
	}
	r.forced = true
	return self.insertNote(r, target, nixedit.Override{Value: v}, " (an override, lib.mkForce)")
}

func (self *hostNix) insert(r editReq, name string, v any) error {
	return self.insertNote(r, name, v, "")
}

// insertNote adds path = v; to a file of the folder, made when missing.
func (self *hostNix) insertNote(r editReq, name string, v any, note string) error {
	rel := path.Join(self.dir, name)
	if _, ok := self.cur[rel]; !ok {
		header := ""
		if f, ok := fileHeaders[name]; ok {
			header = fmt.Sprintf(f, self.host)
		}
		self.cur[rel] = []byte(nixedit.Module(header, nil))
		self.paths = append(self.paths, rel)
	}
	f, err := self.file(rel)
	if err != nil {
		return err
	}
	var edits []nixedit.Edit
	if _, isOverride := v.(nixedit.Override); isOverride {
		e, ok, err := f.EnsureArg("lib")
		if err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		if ok {
			edits = append(edits, e)
		}
	}
	e, err := f.Insert(r.path, nixedit.Render(v))
	if err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	edits = append(edits, e)
	return self.apply(r, rel, note, edits...)
}

// apply makes edits to one file in memory, and lays it out: first as it
// was, when nixfmt lays it out differently (that goes in a commit of its
// own), then changed. Every check of a written file runs here.
func (self *hostNix) apply(r editReq, rel, note string, edits ...nixedit.Edit) error {
	src := self.cur[rel]
	if orig, ok := self.orig[rel]; ok && bytes.Equal(src, orig) {
		laid, err := self.tools.Format(rel, src)
		if err != nil {
			return err
		}
		if !bytes.Equal(laid, src) {
			// The edits are against src; laying it out first would move them.
			// Lay out the original on its own (a commit of its own), and the
			// changed file in full.
			checked, err := self.tools.Finish(rel, src)
			if err != nil {
				return err
			}
			self.fmtd[rel] = checked
		}
	}
	changed, err := nixedit.Apply(src, edits...)
	if err != nil {
		return err
	}
	out, err := self.tools.Finish(rel, changed)
	if err != nil {
		return err
	}
	self.cur[rel] = out
	r.file = rel
	self.reqs = append(self.reqs, r)
	self.notes = append(self.notes, r.describe()+" in "+rel+note)
	return nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func keysSorted[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// changedFiles are the files that differ from what they were.
func (self *hostNix) changedFiles() []string {
	var out []string
	for _, rel := range self.paths {
		if orig, ok := self.orig[rel]; !ok || !bytes.Equal(orig, self.cur[rel]) {
			out = append(out, rel)
		}
	}
	return out
}

// Changed says whether anything is to be written.
func (self *hostNix) Changed() bool { return len(self.changedFiles()) > 0 }
