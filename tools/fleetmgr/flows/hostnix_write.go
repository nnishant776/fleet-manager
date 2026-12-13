package flows

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/nixedit"
)

// Diff shows what is to change, file by file, as git diff does.
func (h *hostNix) Diff(x *engine.Ctx) error {
	dir, err := os.MkdirTemp("", "fleetmgr-diff-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	var b strings.Builder
	for _, rel := range h.changedFiles() {
		a, c := filepath.Join(dir, "a", filepath.FromSlash(rel)), filepath.Join(dir, "b", filepath.FromSlash(rel))
		for p, data := range map[string][]byte{a: h.orig[rel], c: h.cur[rel]} {
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				return err
			}
			if data != nil {
				if err := os.WriteFile(p, data, 0o600); err != nil {
					return err
				}
			}
		}
		from := a
		if _, ok := h.orig[rel]; !ok {
			from = "/dev/null"
		}
		out, _ := engine.Silently(x, nil, "git", "diff", "--no-index", "--no-color", "--", from, c)
		out = strings.ReplaceAll(out, filepath.ToSlash(filepath.Join(dir, "a"))+"/", "")
		out = strings.ReplaceAll(out, filepath.ToSlash(filepath.Join(dir, "b"))+"/", "")
		b.WriteString(out + "\n")
	}
	x.UI.Text(strings.TrimRight(b.String(), "\n"))
	return nil
}

// Write writes the changed files, stages them (a flake sees only what git
// tracks), and checks the evaluated host:
//   - each setting has the value asked for, from the file changed;
//   - the host still evaluates;
//   - its way in stays: SSH, the support account and its keys, and the
//     addresses it updates from, unless one of them is what was asked.
//
// Any failure puts every file back as it was and keeps the failed versions
// for you to look at.
func (h *hostNix) Write(x *engine.Ctx) error {
	if h.written || !h.Changed() {
		return nil
	}
	if x.Options.DryRun {
		x.UI.Skip("dry run: nothing is written, so the evaluated host is not checked")
		return nil
	}
	if !h.newHost {
		a, err := h.access(x)
		if err != nil {
			return err
		}
		h.before = &a
	}
	files := h.changedFiles()
	for _, rel := range files {
		p := filepath.Join(h.flake, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, h.cur[rel], 0o644); err != nil {
			h.restore(x, files)
			return err
		}
	}
	h.written = true
	if _, err := engine.Silently(x, nil, "git", append([]string{"-C", h.flake, "add", "--"}, files...)...); err != nil {
		h.restore(x, files)
		return fmt.Errorf("git add: %w", err)
	}
	if err := h.verify(x); err != nil {
		kept := h.keepFailed(files)
		h.restore(x, files)
		if kept != "" {
			err = fmt.Errorf("%w\nThe files as they would have been are in %s; %s is as it was", err, kept, h.dir)
		}
		return err
	}
	return nil
}

func (h *hostNix) verify(x *engine.Ctx) error {
	var paths [][]string
	for _, r := range h.reqs {
		paths = append(paths, r.path)
	}
	infos, err := h.query(x, paths...)
	if err != nil {
		return err
	}
	for i, r := range h.reqs {
		info := infos[i]
		p := nixedit.PathString(r.path)
		switch r.op {
		case opSet:
			if info.HasValue && !jsonEqual(info.Value, r.value) {
				return fmt.Errorf("%s evaluates to %s, not %s, after the change", p, oneLine(string(info.Value)), oneLine(nixedit.Render(r.value)))
			}
			if !contains(info.Files, r.file) {
				return fmt.Errorf("%s does not come from %s after the change, but from %s", p, r.file, strings.Join(info.Files, ", "))
			}
		case opUnset:
			if contains(info.Files, r.file) {
				return fmt.Errorf("%s still comes from %s after the change", p, r.file)
			}
		case opAdd:
			if !listHas(h.listValue(info), r.value) {
				return fmt.Errorf("%s does not hold %s after the change", p, oneLine(nixedit.Render(r.value)))
			}
		case opRemove:
			if listHas(h.listValue(info), r.value) {
				return fmt.Errorf("%s still holds %s after the change: another definition adds it.\nRun again with --override to fix the whole list with lib.mkForce", p, oneLine(nixedit.Render(r.value)))
			}
		case opDeclare:
			if !info.Entry {
				return fmt.Errorf("%s is not declared after the change", p)
			}
		case opUndeclare:
			if info.Entry {
				return fmt.Errorf("%s is still declared after the change, outside %s", p, h.dir)
			}
		}
	}
	if err := h.drvPath(x); err != nil {
		return err
	}
	after, err := h.access(x)
	if err != nil {
		return err
	}
	return h.checkAccess(after)
}

// asked says whether a change was asked of the option at p.
func (h *hostNix) asked(p ...string) bool {
	for _, r := range h.reqs {
		if nixedit.PathString(r.path) == nixedit.PathString(p) {
			return true
		}
	}
	return false
}

func (h *hostNix) checkAccess(a accessFacts) error {
	way := func(f accessFacts) bool { return f.Keys > 0 || f.FromSecrets }
	if h.before == nil {
		switch {
		case !a.SSH:
			return errors.New("the host would have no SSH: nothing could reach it")
		case !a.Support || !way(a):
			return errors.New("the host would have no way in for support: no keys, and none from the secrets")
		}
		return nil
	}
	b := *h.before
	same := func(x, y *string) bool { return x == nil && y == nil || x != nil && y != nil && *x == *y }
	switch {
	case b.SSH && !a.SSH:
		return errors.New("the change turns SSH off: nothing could reach the host. Nothing is written")
	case b.Support && !a.Support:
		return errors.New("the change turns the support account off: you would lose your way in. Nothing is written")
	case way(b) && !way(a):
		return errors.New("the change leaves the support account no key: you would lose your way in. Nothing is written")
	case !same(b.Repo, a.Repo) && !h.asked("conf", "fleet", "repo", "url"):
		return errors.New("the change moves the address the host updates from, which was not asked. Nothing is written")
	case !same(b.SecretsRepo, a.SecretsRepo) && !h.asked("conf", "secrets", "repo", "url"):
		return errors.New("the change moves the address the host takes its secrets from, which was not asked. Nothing is written")
	case !same(b.Delivery, a.Delivery) && !h.asked("conf", "fleet", "delivery", "url"):
		return errors.New("the change moves the store the host takes its configuration from, which was not asked. Nothing is written")
	}
	return nil
}

// restore puts every file back as it was, and unstages it.
func (h *hostNix) restore(x *engine.Ctx, files []string) {
	_, _ = engine.Silently(x, nil, "git", append([]string{"-C", h.flake, "reset", "-q", "--"}, files...)...)
	for _, rel := range files {
		p := filepath.Join(h.flake, filepath.FromSlash(rel))
		if orig, ok := h.orig[rel]; ok {
			_ = os.WriteFile(p, orig, 0o644)
		} else {
			_ = os.Remove(p)
		}
	}
	h.written = false
}

func (h *hostNix) keepFailed(files []string) string {
	dir, err := os.MkdirTemp("", "fleetmgr-failed-"+h.host+"-")
	if err != nil {
		return ""
	}
	for _, rel := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if os.MkdirAll(filepath.Dir(p), 0o700) != nil || os.WriteFile(p, h.cur[rel], 0o600) != nil {
			return ""
		}
	}
	return dir
}

// Commit writes and checks the changes, shows them, and on your yes commits
// them: a commit that only lays out files nixfmt lays out differently
// first, when there are any, then the change. Without a yes every file goes
// back as it was.
func (h *hostNix) Commit(x *engine.Ctx, subject, body string) error {
	if !h.Changed() {
		x.UI.Skip("nothing to change")
		return nil
	}
	x.UI.Text(strings.Join(h.notes, "\n"))
	if err := h.Write(x); err != nil {
		return err
	}
	if err := h.Diff(x); err != nil {
		h.restore(x, h.changedFiles())
		return err
	}
	ok, err := x.Approve("Commit this to " + h.dir + "?")
	if err != nil || !ok {
		if !x.Options.DryRun {
			h.restore(x, h.changedFiles())
		}
		return err
	}
	files := h.changedFiles()
	if len(h.fmtd) > 0 {
		var laid []string
		for _, rel := range keysSorted(h.fmtd) {
			if err := os.WriteFile(filepath.Join(h.flake, filepath.FromSlash(rel)), h.fmtd[rel], 0o644); err != nil {
				h.restore(x, files)
				return err
			}
			laid = append(laid, rel)
		}
		if _, err := engine.Cmd("git", append([]string{"-C", h.flake, "commit", "-q",
			"-m", "style(hosts): lay out " + strings.Join(baseNames(laid), ", ") + " of " + h.host + " with nixfmt",
			"-m", "Before fleetmgr changes them, so that the change's own commit shows only the change. Nix reads them as before.",
			"--"}, laid...)...).OK("committed the layout of " + strings.Join(laid, ", ")).Run(x); err != nil {
			h.restore(x, files)
			return err
		}
		for _, rel := range files {
			if err := os.WriteFile(filepath.Join(h.flake, filepath.FromSlash(rel)), h.cur[rel], 0o644); err != nil {
				return err
			}
		}
		if _, err := engine.Silently(x, nil, "git", append([]string{"-C", h.flake, "add", "--"}, files...)...); err != nil {
			return err
		}
	}
	if body != "" {
		body += "\n\n"
	}
	body += strings.Join(h.notes, "\n")
	if _, err := engine.Cmd("git", append([]string{"-C", h.flake, "commit", "-q", "-m", subject, "-m", body, "--"}, files...)...).
		OK("committed: " + subject).Run(x); err != nil {
		return err
	}
	return nil
}

func baseNames(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = path.Base(p)
	}
	return out
}

// newHostNix is a host folder being made: files fleetmgr renders, which the
// changes after (host new's --set) edit like any other.
func newHostNix(x *engine.Ctx, host, dir string, files map[string][]byte) (*hostNix, error) {
	h := &hostNix{
		flake: x.Value("flake"), host: host, dir: dir, attr: "nixosConfigurations",
		tools: &nixedit.Tools{}, orig: map[string][]byte{}, cur: map[string][]byte{}, fmtd: map[string][]byte{},
		newHost: true,
	}
	for _, name := range keysSorted(files) {
		rel := path.Join(dir, name)
		out, err := h.tools.Finish(rel, files[name])
		if err != nil {
			return nil, err
		}
		if _, err := h.tools.Read(rel, out); err != nil {
			return nil, err
		}
		h.paths = append(h.paths, rel)
		h.cur[rel] = out
	}
	return h, nil
}

// Rendered is the files as they will be written, by name in the folder.
func (h *hostNix) Rendered() map[string][]byte {
	out := map[string][]byte{}
	for _, rel := range h.paths {
		out[strings.TrimPrefix(rel, h.dir+"/")] = h.cur[rel]
	}
	return out
}

// valueFor parses a value given as text into what the option's type takes.
func valueFor(info optionInfo, text string, item bool) (any, error) {
	t, values := info.Type, info.Values
	if item || t == "nullOr" {
		if t == "nullOr" && !item && text == "null" {
			return nil, nil
		}
		if t == "listOf" || t == "nullOr" {
			t, values = info.Elem, info.ElemValues
		}
	}
	switch {
	case t == "bool":
		switch strings.ToLower(text) {
		case "true", "yes", "on":
			return true, nil
		case "false", "no", "off":
			return false, nil
		}
		return nil, fmt.Errorf("%q is not true or false", text)
	case t == "enum":
		for _, v := range values {
			if fmt.Sprint(v) == text {
				if n, ok := v.(json.Number); ok {
					i, err := n.Int64()
					return i, err
				}
				return v, nil
			}
		}
		var names []string
		for _, v := range values {
			names = append(names, fmt.Sprint(v))
		}
		return nil, fmt.Errorf("%q is not one of %s", text, strings.Join(names, ", "))
	case t == "int" || strings.HasPrefix(t, "unsignedInt") || strings.HasPrefix(t, "signedInt") || t == "positiveInt" || t == "intBetween" || t == "port":
		var n int64
		if _, err := fmt.Sscan(text, &n); err != nil || fmt.Sprint(n) != strings.TrimSpace(text) {
			return nil, fmt.Errorf("%q is not a whole number", text)
		}
		return n, nil
	case t == "str" || t == "nonEmptyStr" || t == "singleLineStr" || t == "strMatching":
		return text, nil
	}
	if info.Type == "listOf" && !item {
		return nil, errors.New("a list: add or remove its items one at a time")
	}
	return nil, fmt.Errorf("fleetmgr does not write an option of type %s; change it by hand", info.Type)
}

// valueKinds is the input a value of the option's type is asked with.
func valueKind(info optionInfo, item bool) (kind string, choices []string) {
	t, values := info.Type, info.Values
	if item || t == "nullOr" || t == "listOf" {
		if t == "listOf" || t == "nullOr" {
			t, values = info.Elem, info.ElemValues
		}
	}
	switch t {
	case "bool":
		return "bool", []string{"true", "false"}
	case "enum":
		for _, v := range values {
			choices = append(choices, fmt.Sprint(v))
		}
		return "choice", choices
	}
	return "text", nil
}
