package nixedit

import (
	"encoding/json"
	"errors"
	"io/fs"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func needTools(t *testing.T) *Tools {
	t.Helper()
	for _, tool := range []string{"nix-instantiate", "nixfmt"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not on PATH", tool)
		}
	}
	tools := &Tools{}
	t.Cleanup(tools.Close)
	return tools
}

func mustParse(t *testing.T, src string) *File {
	t.Helper()
	f, err := Parse([]byte(src))
	if err != nil {
		t.Fatalf("parse: %v\n%s", err, src)
	}
	return f
}

func path(s string) []string {
	p, err := SplitPath(s)
	if err != nil {
		panic(err)
	}
	return p
}

// The shapes a setting can be written in, and what the scan finds.
func TestFind(t *testing.T) {
	cases := []struct {
		name, src, path string
		want            []string // kind:line, with the wrappers: Exact:3 mkIf
	}{
		{"dotted", "{ ... }:\n{\n  conf.host.name = \"a\";\n}\n", "conf.host.name", []string{"Exact:3"}},
		{"nested", "{\n  conf = {\n    host = {\n      name = \"a\";\n    };\n  };\n}\n", "conf.host.name", []string{"Exact:4"}},
		{"mixed", "{\n  conf = { host.name = \"a\"; };\n}\n", "conf.host.name", []string{"Exact:2"}},
		{"let before the set", "{ lib, ... }:\nlet x = 1; in\n{\n  conf.host.name = \"a\";\n}\n", "conf.host.name", []string{"Exact:4"}},
		{"explicit config", "{ lib, ... }:\n{\n  options.x = 1;\n  config = {\n    conf.host.name = \"a\";\n  };\n}\n", "conf.host.name", []string{"Exact:5"}},
		{"explicit config dotted", "{\n  options.x = 1;\n  config.conf.host.name = \"a\";\n}\n", "conf.host.name", []string{"Exact:3"}},
		{"under mkIf", "{ lib, ... }:\n{\n  conf = lib.mkIf true {\n    host.name = \"a\";\n  };\n}\n", "conf.host.name", []string{"Exact:4 mkIf"}},
		{"value under mkForce", "{ lib, ... }:\n{\n  conf.host.name = lib.mkForce \"a\";\n}\n", "conf.host.name", []string{"Exact:3"}},
		{"mkMerge", "{ lib, ... }:\n{\n  config = lib.mkMerge [\n    { conf.host.name = \"a\"; }\n    (lib.mkIf false { conf.host.name = \"b\"; })\n  ];\n}\n", "conf.host.name", []string{"Exact:4 mkMerge", "Exact:5 mkMerge mkIf"}},
		{"twice", "{\n  conf.host.name = \"a\";\n  conf.host = { name = \"b\"; };\n}\n", "conf.host.name", []string{"Exact:2", "Exact:3"}},
		{"computed set", "{ lib, ... }:\nlet common = { name = \"a\"; }; in\n{\n  conf.host = common;\n}\n", "conf.host.name", []string{"Opaque:4"}},
		{"set merged with //", "{\n  conf.host = { } // { name = \"a\"; };\n}\n", "conf.host.name", []string{"Opaque:2"}},
		{"inherit", "{ lib, ... }:\nlet conf = { }; in\n{\n  inherit conf;\n}\n", "conf.host.name", []string{"Opaque:4"}},
		{"interpolated name", "{\n  conf.${\"host\"}.name = \"a\";\n}\n", "conf.host.name", []string{"Opaque:2"}},
		{"quoted names", "{\n  sops.secrets.\"wifi/home\" = { };\n}\n", `sops.secrets."wifi/home"`, []string{"Exact:2"}},
		{"inside an entry", "{\n  sops.secrets.\"x\".mode = \"0400\";\n}\n", `sops.secrets.x`, []string{"Inside:2"}},
		{"elsewhere", "{\n  conf.role = \"a\";\n  boot.loader.grub.device = \"/dev/sda\";\n}\n", "conf.host.name", nil},
		{"with lib", "{ lib, ... }:\nwith lib;\n{\n  conf.host.name = mkDefault \"a\";\n}\n", "conf.host.name", []string{"Exact:4 with"}},
		{"body is a call", "{ lib, ... }:\nimport ./other.nix\n", "conf.host.name", []string{"Opaque:2"}},
		{"comments around", "{\n  # the name\n  conf.host.name = \"a\"; # trailing\n}\n", "conf.host.name", []string{"Exact:3"}},
	}
	kinds := map[SpotKind]string{Exact: "Exact", Inside: "Inside", Opaque: "Opaque"}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := mustParse(t, c.src)
			var got []string
			for _, s := range f.Find(path(c.path)) {
				d := kinds[s.Kind] + ":" + strconv.Itoa(s.Line())
				for _, w := range s.Under {
					d += " " + w.Name
				}
				got = append(got, d)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("Find(%s) = %v, want %v", c.path, got, c.want)
			}
		})
	}
}

func TestPeelAndPriority(t *testing.T) {
	f := mustParse(t, "{ lib, ... }:\n{\n  a = lib.mkForce (lib.mkIf true \"x\");\n  b = lib.mkOverride 60 [ 1 ];\n  c = mkDefault 2;\n  d = lib.mkMerge [ 1 ];\n}\n")
	for _, c := range []struct {
		path      string
		wantKind  string
		wantPrio  int
		wantCond  bool
		wantNames []string
	}{
		{"a", "string_expression", 50, true, []string{"mkForce", "mkIf"}},
		{"b", "list_expression", 60, false, []string{"mkOverride"}},
		{"c", "integer_expression", 1000, false, []string{"mkDefault"}},
		{"d", "apply_expression", 100, false, nil},
	} {
		spots := f.Find([]string{c.path})
		inner, ws := Peel(spots[0].Value)
		var names []string
		for _, w := range ws {
			names = append(names, w.Name)
		}
		if inner.Kind() != c.wantKind || Priority(ws) != c.wantPrio || Conditional(ws) != c.wantCond || !reflect.DeepEqual(names, c.wantNames) {
			t.Errorf("%s: %s %d %v %v", c.path, inner.Kind(), Priority(ws), Conditional(ws), names)
		}
	}
}

func TestDecode(t *testing.T) {
	f := mustParse(t, `{
  s = "a\"b\\c\${x}\n";
  i = -3;
  fl = 2.5;
  b = true;
  n = null;
  p = ../../fleet/allowed_signers;
  l = [ "x" 1 false ];
  a = { x.y = "z"; };
  ind = ''
    one
      two
  '';
}
`)
	want := map[string]any{
		"s":   "a\"b\\c${x}\n",
		"i":   int64(-3),
		"fl":  2.5,
		"b":   true,
		"n":   nil,
		"p":   Path("../../fleet/allowed_signers"),
		"l":   []any{"x", int64(1), false},
		"a":   Attrs{{Key: []string{"x", "y"}, Value: "z"}},
		"ind": "one\n  two\n",
	}
	for k, w := range want {
		v, err := Decode(f.Find([]string{k})[0].Value)
		if err != nil || !reflect.DeepEqual(v, w) {
			t.Errorf("%s = %#v (%v), want %#v", k, v, err, w)
		}
	}
	g := mustParse(t, "{ x = \"a${b}\"; y = rec { }; z = f 1; }")
	for _, k := range []string{"x", "y", "z"} {
		if _, err := Decode(g.Find([]string{k})[0].Value); err == nil {
			t.Errorf("%s decoded, want refused", k)
		}
	}
}

// Each change, laid out by nixfmt, byte for byte.
func TestEdits(t *testing.T) {
	tools := needTools(t)
	cases := []struct {
		name, src string
		edit      func(f *File) ([]Edit, error)
		want      string
	}{
		{
			name: "set a value in place, keeping comments",
			src:  "{ ... }:\n{\n  # who it is\n  conf.host.name = \"a\"; # trailing\n  conf.role = \"x\";\n}\n",
			edit: func(f *File) ([]Edit, error) {
				e, err := SetValue(f.Find(path("conf.host.name"))[0], String("b"))
				return []Edit{e}, err
			},
			want: "{ ... }:\n{\n  # who it is\n  conf.host.name = \"b\"; # trailing\n  conf.role = \"x\";\n}\n",
		},
		{
			name: "keep mkForce around the value",
			src:  "{ lib, ... }:\n{\n  conf.host.name = lib.mkForce \"a\";\n}\n",
			edit: func(f *File) ([]Edit, error) {
				e, err := SetValue(f.Find(path("conf.host.name"))[0], String("b"))
				return []Edit{e}, err
			},
			want: "{ lib, ... }:\n{\n  conf.host.name = lib.mkForce \"b\";\n}\n",
		},
		{
			name: "add into the deepest set that holds part of the path",
			src:  "{ ... }:\n{\n  conf = {\n    networking = {\n      backend = \"networkd\";\n    };\n  };\n}\n",
			edit: func(f *File) ([]Edit, error) {
				e, err := f.Insert(path("conf.networking.wifi.enable"), "true")
				return []Edit{e}, err
			},
			want: "{ ... }:\n{\n  conf = {\n    networking = {\n      backend = \"networkd\";\n      wifi.enable = true;\n    };\n  };\n}\n",
		},
		{
			name: "add at the end of the module's set",
			src:  "{ ... }:\n{\n  boot.loader.grub.device = \"/dev/sda\";\n}\n",
			edit: func(f *File) ([]Edit, error) {
				e, err := f.Insert(path("conf.host.timezone"), String("Europe/Berlin"))
				return []Edit{e}, err
			},
			want: "{ ... }:\n{\n  boot.loader.grub.device = \"/dev/sda\";\n  conf.host.timezone = \"Europe/Berlin\";\n}\n",
		},
		{
			name: "add into an empty module",
			src:  "{ ... }:\n{\n}\n",
			edit: func(f *File) ([]Edit, error) {
				e, err := f.Insert(path(`sops.secrets."wifi/home"`), "{ }")
				return []Edit{e}, err
			},
			want: "{ ... }:\n{\n  sops.secrets.\"wifi/home\" = { };\n}\n",
		},
		{
			name: "add under config in an explicit module",
			src:  "{ lib, ... }:\n{\n  options.x = lib.mkOption { };\n  config = {\n    conf.role = \"server\";\n  };\n}\n",
			edit: func(f *File) ([]Edit, error) {
				e, err := f.Insert(path("conf.host.timezone"), String("UTC"))
				return []Edit{e}, err
			},
			want: "{ lib, ... }:\n{\n  options.x = lib.mkOption { };\n  config = {\n    conf.role = \"server\";\n    conf.host.timezone = \"UTC\";\n  };\n}\n",
		},
		{
			name: "remove a binding and the comment above it",
			src:  "{ ... }:\n{\n  sops.secrets = {\n    # the old one\n    \"a\" = { };\n    \"b\" = { };\n  };\n}\n",
			edit: func(f *File) ([]Edit, error) {
				return []Edit{f.RemoveBinding(f.Find(path(`sops.secrets.a`))[0].Binding)}, nil
			},
			want: "{ ... }:\n{\n  sops.secrets = {\n    \"b\" = { };\n  };\n}\n",
		},
		{
			name: "append to a list",
			src:  "{ ... }:\n{\n  conf.fleet.support.sshKeys = [\n    \"ssh-ed25519 AAAA one\"\n  ];\n}\n",
			edit: func(f *File) ([]Edit, error) {
				e, err := f.ListAppend(f.Find(path("conf.fleet.support.sshKeys"))[0].Value, String("ssh-ed25519 BBBB two"))
				return []Edit{e}, err
			},
			want: "{ ... }:\n{\n  conf.fleet.support.sshKeys = [\n    \"ssh-ed25519 AAAA one\"\n    \"ssh-ed25519 BBBB two\"\n  ];\n}\n",
		},
		{
			name: "remove from a list",
			src:  "{ ... }:\n{\n  conf.fleet.support.sshKeys = [\n    \"ssh-ed25519 AAAA one\"\n    \"ssh-ed25519 BBBB two\"\n  ];\n}\n",
			edit: func(f *File) ([]Edit, error) {
				return f.ListRemove(f.Find(path("conf.fleet.support.sshKeys"))[0].Value, "ssh-ed25519 AAAA one")
			},
			want: "{ ... }:\n{\n  conf.fleet.support.sshKeys = [\n    \"ssh-ed25519 BBBB two\"\n  ];\n}\n",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, err := tools.Read("t.nix", []byte(c.src))
			if err != nil {
				t.Fatal(err)
			}
			edits, err := c.edit(f)
			if err != nil {
				t.Fatal(err)
			}
			changed, err := Apply(f.Src, edits...)
			if err != nil {
				t.Fatal(err)
			}
			out, err := tools.Finish("t.nix", changed)
			if err != nil {
				t.Fatal(err)
			}
			if string(out) != c.want {
				t.Errorf("got\n%s\nwant\n%s", out, c.want)
			}
		})
	}
}

func TestNotEditable(t *testing.T) {
	f := mustParse(t, "{ lib, ... }:\nlet n = \"a\"; in\n{\n  conf.host.name = n;\n  conf.role = \"x${n}\";\n}\n")
	for _, p := range []string{"conf.host.name", "conf.role"} {
		if _, err := SetValue(f.Find(path(p))[0], String("b")); !errors.Is(err, ErrNotEditable) {
			t.Errorf("%s: %v, want ErrNotEditable", p, err)
		}
	}
	g := mustParse(t, "{ lib, ... }:\nlib.mkIf true {\n  conf.role = \"x\";\n}\n")
	if _, err := g.Insert(path("conf.host.name"), String("a")); !errors.Is(err, ErrNoPlace) {
		t.Errorf("insert into a mkIf body: %v, want ErrNoPlace", err)
	}
}

// Adding then removing gives back the file's bytes.
func TestInsertThenRemove(t *testing.T) {
	for _, src := range []string{
		"{ ... }:\n{\n  conf.role = \"x\";\n}\n",
		"{ ... }:\n{\n  conf = {\n    role = \"x\";\n  };\n}\n",
	} {
		f := mustParse(t, src)
		e, err := f.Insert(path(`sops.secrets."a/b"`), "{ }")
		if err != nil {
			t.Fatal(err)
		}
		added, _ := Apply(f.Src, e)
		g := mustParse(t, string(added))
		back, _ := Apply(g.Src, g.RemoveBinding(g.Find(path(`sops.secrets."a/b"`))[0].Binding))
		if string(back) != src {
			t.Errorf("got\n%s\nwant\n%s", back, src)
		}
	}
}

// Setting a value to what it is changes nothing.
func TestSetSameIsIdempotent(t *testing.T) {
	src := "{ ... }:\n{\n  conf.host.name = \"a\";\n}\n"
	f := mustParse(t, src)
	e, _ := SetValue(f.Find(path("conf.host.name"))[0], String("a"))
	out, _ := Apply(f.Src, e)
	if string(out) != src {
		t.Errorf("got %q", out)
	}
}

// Nix reads every rendered string as the string itself.
func TestStringsRoundTrip(t *testing.T) {
	tools := needTools(t)
	r := rand.New(rand.NewSource(1))
	alphabet := []string{"a", "\"", "\\", "$", "{", "}", "${", "\n", "\t", "''", "'", "é", " ", "#", "/*"}
	var items []any
	var want []string
	for i := 0; i < 60; i++ {
		var b strings.Builder
		for j := 0; j < r.Intn(10); j++ {
			b.WriteString(alphabet[r.Intn(len(alphabet))])
		}
		items = append(items, b.String())
		want = append(want, b.String())
	}
	src := Render(items)
	out, errb, err := tools.run(nil, "nix-instantiate", "--eval", "--strict", "--json", "-E", src)
	if err != nil {
		t.Fatalf("%v: %s\n%s", err, errb, src)
	}
	var got []string
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
	f := mustParse(t, "{ x = "+src+"; }")
	dec, err := Decode(f.Find([]string{"x"})[0].Value)
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range dec.([]any) {
		if v != want[i] {
			t.Errorf("decode %d: %q, want %q", i, v, want[i])
		}
	}
}

func TestRenderModule(t *testing.T) {
	tools := needTools(t)
	var host Attrs
	host.Set("laptop3", "name").Note("Installed with it.", "26.11", "stateVersion")
	var body Attrs
	body.Set(host, "conf", "host").
		Set(Path("../../fleet/allowed_signers"), "conf", "fleet", "signing", "allowedSignersFile").
		Set([]string{"wheel", "video"}, "conf", "users", "accounts", "alice", "groups").
		Set(Override{Value: []any{}}, "users", "users", "root", "openssh", "authorizedKeys", "keys").
		Set(Attrs{}, "sops", "secrets", "wifi/home")
	src := Module("laptop3, set up by fleetmgr.", body)
	out, err := tools.Finish("conf.nix", []byte(src))
	if err != nil {
		t.Fatalf("%v\n%s", err, src)
	}
	want := `# laptop3, set up by fleetmgr.
{ lib, ... }:
{
  conf.host = {
    name = "laptop3";
    # Installed with it.
    stateVersion = "26.11";
  };
  conf.fleet.signing.allowedSignersFile = ../../fleet/allowed_signers;
  conf.users.accounts.alice.groups = [
    "wheel"
    "video"
  ];
  users.users.root.openssh.authorizedKeys.keys = lib.mkForce [ ];
  sops.secrets."wifi/home" = { };
}
`
	if string(out) != want {
		t.Errorf("got\n%s\nwant\n%s", out, want)
	}
}

// What the checks refuse.
func TestReadRefuses(t *testing.T) {
	tools := needTools(t)
	// tree-sitter-nix reads a//b as a path; Nix as a // b.
	if _, err := tools.Read("t.nix", []byte("a: b: a//b\n")); !errors.Is(err, ErrDisagree) {
		t.Errorf("a//b: %v, want ErrDisagree", err)
	}
	// Nix's own message for a file it cannot read.
	var nixErr *NixError
	if _, err := tools.Read("t.nix", []byte("{ a = ; }\n")); !errors.As(err, &nixErr) {
		t.Errorf("broken file: %v, want a NixError", err)
	}
	// Nix rejects a == b == c; it never reaches the parser.
	if _, err := tools.Read("t.nix", []byte("x: a == b == c\n")); !errors.As(err, &nixErr) {
		t.Errorf("a == b == c: %v, want a NixError", err)
	}
	// The pipe operators: tree-sitter-nix does not know them.
	if out, _, err := tools.run(nil, "nix-instantiate", "--parse", "--extra-experimental-features", "pipe-operators", "-E", "x: x |> f"); err == nil && len(out) > 0 {
		if _, err := tools.Read("t.nix", []byte("x: x |> f\n")); err == nil {
			t.Errorf("pipes: read, want refused")
		}
	}
	// A plain file reads.
	if _, err := tools.Read("t.nix", []byte("{ lib, x, y, c, ... }: { a = lib.mkIf (x || y) [ 1 2 ]; b = c.d or 3; }\n")); err != nil {
		t.Errorf("plain file: %v", err)
	}
}

func TestImports(t *testing.T) {
	f := mustParse(t, "{ ... }:\n{\n  imports = [ ./previous/configuration.nix ../shared.nix (import ./x.nix) ];\n}\n")
	want := []string{"./previous/configuration.nix", "../shared.nix"}
	if got := f.Imports(); !reflect.DeepEqual(got, want) {
		t.Errorf("Imports = %v, want %v", got, want)
	}
}

func TestSplitPath(t *testing.T) {
	for in, want := range map[string][]string{
		"conf.host.name":           {"conf", "host", "name"},
		`sops.secrets."wifi/home"`: {"sops", "secrets", "wifi/home"},
		`a."b.c".d`:                {"a", "b.c", "d"},
	} {
		got, err := SplitPath(in)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("SplitPath(%s) = %v %v", in, got, err)
		}
		if back := PathString(got); back != in {
			t.Errorf("PathString(%v) = %s, want %s", got, back, in)
		}
	}
	for _, bad := range []string{"", "a..b", "a.", `a."b`, ".a"} {
		if _, err := SplitPath(bad); err == nil {
			t.Errorf("SplitPath(%q) accepted", bad)
		}
	}
}

// Every .nix file of this repository reads: the parser agrees with Nix on
// all of them. Skipped where the repository is not around (the Nix build
// has only tools/fleetmgr).
func TestReadRepository(t *testing.T) {
	tools := needTools(t)
	root := filepath.Join("..", "..", "..", "..")
	if _, err := os.Stat(filepath.Join(root, "flake.nix")); err != nil {
		t.Skip("not in the repository")
	}
	n := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "result") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(p, ".nix") {
			return nil
		}
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if _, err := tools.Read(p, src); err != nil {
			t.Errorf("%v", err)
		}
		n++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d files read", n)
}

// fleetmgr embeds only the Nix grammar: gotreesitter ships some 200 others,
// some under copyleft licences, which the build tags leave out.
func TestSubsetBuild(t *testing.T) {
	if !subsetBuild {
		t.Fatal("built without -tags grammar_subset,grammar_subset_nix: every grammar gotreesitter ships is embedded")
	}
}

func TestEnsureArg(t *testing.T) {
	tools := needTools(t)
	for src, want := range map[string]string{
		"{ ... }:\n{\n  a = 1;\n}\n":         "{ lib, ... }:\n{\n  a = 1;\n}\n",
		"{ config, ... }:\n{\n  a = 1;\n}\n": "{ lib, config, ... }:\n{\n  a = 1;\n}\n",
		"{ lib, ... }:\n{\n  a = 1;\n}\n":    "{ lib, ... }:\n{\n  a = 1;\n}\n",
		"{\n  a = 1;\n}\n":                   "{ lib, ... }:\n{\n  a = 1;\n}\n",
	} {
		f := mustParse(t, src)
		e, ok, err := f.EnsureArg("lib")
		if err != nil {
			t.Fatal(err)
		}
		out := []byte(src)
		if ok {
			out, _ = Apply(f.Src, e)
		}
		got, err := tools.Finish("t.nix", out)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("%q: got %q, want %q", src, got, want)
		}
	}
}
