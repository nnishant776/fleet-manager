package flows

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/nixedit"
)

// optionInfo is what evaluating the host says about one option path: the
// option's type and help, and where its value comes from. Files are the
// files of the definitions that win (the module system keeps only the
// highest priority, and drops a lib.mkIf that is false), relative to the
// checkout, or as the store path for a file outside it.
type optionInfo struct {
	Exists      bool            `json:"exists"`
	Rest        []string        `json:"rest"`
	Type        string          `json:"type"`
	Values      []any           `json:"values"`
	Elem        string          `json:"elem"`
	ElemValues  []any           `json:"elemValues"`
	Description string          `json:"description"`
	ReadOnly    bool            `json:"readOnly"`
	Prio        int             `json:"prio"`
	Files       []string        `json:"files"`
	Defined     bool            `json:"defined"`
	HasValue    bool            `json:"hasValue"`
	Value       json.RawMessage `json:"value"`
	Entry       bool            `json:"entry"`
}

// queryExpr evaluates, for each path, what optionInfo holds. A path that
// goes on past an option (sops.secrets."x") is an entry of it: Rest is the
// part past the option, and Entry whether the host defines that entry.
const queryExpr = `o: let
  paths = builtins.fromJSON %s;
  find = set: ps:
    if (set._type or null) == "option" then { opt = set; rest = ps; }
    else if ps == [ ] || !(builtins.isAttrs set) || !(set ? ${builtins.head ps}) then { opt = null; rest = ps; }
    else find set.${builtins.head ps} (builtins.tail ps);
  plain = [ "bool" "str" "nonEmptyStr" "singleLineStr" "strMatching" "enum" "int" "float" "number"
    "unsignedInt" "positiveInt" "signedInt8" "signedInt16" "signedInt32" "unsignedInt8"
    "unsignedInt16" "unsignedInt32" "intBetween" "port" ];
  isPlain = t: builtins.elem t.name plain
    || ((t.name == "nullOr" || t.name == "listOf") && builtins.elem (t.nestedTypes.elemType.name or "") plain);
  hasPath = v: ps: ps == [ ] || (builtins.isAttrs v && v ? ${builtins.head ps} && hasPath v.${builtins.head ps} (builtins.tail ps));
  info = p: let
    f = find o p;
    opt = f.opt;
    t = opt.type;
    elem = t.nestedTypes.elemType or null;
    d = opt.description or "";
    v = builtins.tryEval (builtins.deepSeq opt.value opt.value);
    entry = builtins.tryEval (hasPath opt.value f.rest);
  in if opt == null then { exists = false; } else {
    exists = true;
    rest = f.rest;
    type = t.name;
    values = t.functor.payload.values or null;
    elem = if elem == null then null else elem.name;
    elemValues = if elem == null then null else elem.functor.payload.values or null;
    description = if builtins.isString d then d else d.text or "";
    readOnly = opt.readOnly or false;
    prio = opt.highestPrio or 1500;
    files = map (x: x.file) (opt.definitionsWithLocations or [ ]);
    defined = opt.isDefined or false;
    hasValue = f.rest == [ ] && isPlain t && v.success;
    value = if f.rest == [ ] && isPlain t && v.success then v.value else null;
    entry = f.rest != [ ] && entry.success && entry.value;
  };
in map info paths`

// query evaluates the host once for every path.
func (self *hostNix) query(x *engine.Ctx, paths ...[]string) ([]optionInfo, error) {
	js, _ := json.Marshal(paths)
	expr := fmt.Sprintf(queryExpr, nixedit.String(string(js)))
	res, err := fleetmgr.Nix("eval", "--json", self.flake+"#"+self.attr+"."+self.host+".options", "--apply", expr).
		ReadOnly().Quiet().Run(x)
	if err != nil {
		return nil, nixFailed("evaluating "+self.host, res, err)
	}
	var out []optionInfo
	dec := json.NewDecoder(bytes.NewReader([]byte(res.Stdout)))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		return nil, fmt.Errorf("evaluating %s: %w", self.host, err)
	}
	if len(out) != len(paths) {
		return nil, fmt.Errorf("evaluating %s: %d answers for %d options", self.host, len(out), len(paths))
	}
	src, err := self.sourcePath(x)
	if err != nil {
		return nil, err
	}
	for i := range out {
		for j, f := range out[i].Files {
			out[i].Files[j] = relativeToSource(src, f)
		}
	}
	return out, nil
}

// sourcePath is the store path Nix copies the checkout to, which the files
// of the definitions are under.
func (self *hostNix) sourcePath(x *engine.Ctx) (string, error) {
	res, err := fleetmgr.Nix("flake", "metadata", "--json", self.flake).ReadOnly().Quiet().Run(x)
	if err != nil {
		return "", nixFailed("reading "+self.flake, res, err)
	}
	var m struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(res.Stdout), &m); err != nil || m.Path == "" {
		return "", fmt.Errorf("reading %s: no store path in its metadata", self.flake)
	}
	return m.Path, nil
}

var storePathRe = regexp.MustCompile(`^/nix/store/[a-z0-9]{32}-[^/]+`)

// relativeToSource is a definition's file relative to the checkout, or the
// file as it is when it is not under the checkout's store path.
func relativeToSource(src, file string) string {
	if strings.HasPrefix(file, src+"/") {
		return strings.TrimPrefix(file, src+"/")
	}
	return file
}

// options lists the host's conf.* options that fleetmgr host set can write,
// with their types, for the menu's list.
const optionsExpr = `o: let
  plain = [ "bool" "str" "nonEmptyStr" "singleLineStr" "strMatching" "enum" "int"
    "unsignedInt" "positiveInt" "unsignedInt16" "intBetween" "port" ];
  ok = t: builtins.elem t.name plain
    || ((t.name == "nullOr" || t.name == "listOf") && builtins.elem (t.nestedTypes.elemType.name or "") plain);
  walk = prefix: set:
    if (set._type or null) == "option" then
      (if ok set.type && !(set.readOnly or false) && !(set.internal or false) then [ prefix ] else [ ])
    else if builtins.isAttrs set then
      builtins.concatLists (map (n: walk (prefix ++ [ n ]) set.${n}) (builtins.attrNames set))
    else [ ];
in walk [ "conf" ] o.conf`

// settableOptions are the conf.* paths fleetmgr host set can write on the
// host, as Nix writes them.
func (self *hostNix) settableOptions(x *engine.Ctx) ([]string, error) {
	res, err := fleetmgr.Nix("eval", "--json", self.flake+"#"+self.attr+"."+self.host+".options", "--apply", optionsExpr).
		ReadOnly().Quiet().Run(x)
	if err != nil {
		return nil, nixFailed("listing "+self.host+"'s options", res, err)
	}
	var paths [][]string
	if err := json.Unmarshal([]byte(res.Stdout), &paths); err != nil {
		return nil, fmt.Errorf("listing %s's options: %w", self.host, err)
	}
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = nixedit.PathString(p)
	}
	return out, nil
}

// accessFacts are what keeps the way in to a host: SSH, the support account
// and its keys, and the addresses it updates from.
type accessFacts struct {
	SSH         bool    `json:"ssh"`
	Support     bool    `json:"support"`
	Keys        int     `json:"keys"`
	FromSecrets bool    `json:"fromSecrets"`
	Repo        *string `json:"repo"`
	SecretsRepo *string `json:"secretsRepo"`
	Delivery    *string `json:"delivery"`
}

const accessExpr = `c: {
  ssh = c.services.openssh.enable or false;
  support = c.conf.fleet.support.enable or false;
  keys = builtins.length (c.conf.fleet.support.sshKeys or [ ]);
  fromSecrets = c.conf.fleet.support.keysFromSecrets or false;
  repo = c.conf.fleet.repo.url or null;
  secretsRepo = c.conf.secrets.repo.url or null;
  delivery = c.conf.fleet.delivery.url or null;
}`

func (self *hostNix) access(x *engine.Ctx) (accessFacts, error) {
	var a accessFacts
	res, err := fleetmgr.Nix("eval", "--json", self.flake+"#"+self.attr+"."+self.host+".config", "--apply", accessExpr).
		ReadOnly().Quiet().Run(x)
	if err != nil {
		return a, nixFailed("evaluating "+self.host, res, err)
	}
	if err := json.Unmarshal([]byte(res.Stdout), &a); err != nil {
		return a, fmt.Errorf("evaluating %s: %w", self.host, err)
	}
	return a, nil
}

// drvPath evaluates the whole host: a host that evaluates builds.
func (self *hostNix) drvPath(x *engine.Ctx) error {
	attr := self.flake + "#" + self.attr + "." + self.host + ".config.system.build.toplevel.drvPath"
	if self.attr == "darwinConfigurations" {
		attr = self.flake + "#" + self.attr + "." + self.host + ".system.drvPath"
	}
	res, err := fleetmgr.Nix("eval", "--raw", attr).ReadOnly().Quiet().OK(self.host + " evaluates").Run(x)
	if err != nil {
		return nixFailed(self.host+" does not evaluate", res, err)
	}
	return nil
}

// nixFailed is a nix command's failure with what nix said: from its last
// error on, which comes after the trace, or else its last lines.
func nixFailed(what string, res engine.Result, err error) error {
	lines := strings.Split(strings.TrimRight(res.Stderr, "\n"), "\n")
	from := len(lines) - 10
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "error:") {
			from = i
			break
		}
	}
	msg := strings.TrimSpace(strings.Join(lines[max(from, 0):], "\n"))
	if msg == "" {
		return fmt.Errorf("%s: %w", what, err)
	}
	return fmt.Errorf("%s: %w\n%s", what, err, msg)
}
