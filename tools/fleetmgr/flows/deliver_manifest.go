package flows

// Delivery through a registry, the maintainer's side, part 1: the manifest. A
// host whose conf.fleet.delivery.url is set fetches its configuration and
// secrets from a registry instead of the forge, and takes only what a manifest
// the maintainer signed for it names: the tag delivery/<host> in the
// inventory, pointing at the host's branch, whose message names that commit,
// the secrets repository's host/<host> commit, and each listed user's branch
// as a floor (internal/delivery). This file reads the hosts' settings,
// fetches the tips, and checks the tag, or signs and pushes a new one. A host
// without conf.fleet.delivery.url is never touched here.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/secrets"
)

// deliverySettings is a host's conf.fleet.delivery, and the address of its
// secrets repository, as nix eval reads them.
type deliverySettings struct {
	URL        string `json:"url"`
	ID         string `json:"id"`
	WindowDays int    `json:"windowDays"`
	MaxBytes   int64  `json:"maxBytes"`
	SecretsURL string `json:"secretsUrl"`
}

// defaultWindowDays is the fleet's manifest window when the host's
// configuration does not say (conf.fleet.delivery.windowDays).
const defaultWindowDays = 14

// defaultMaxBytes is the largest file a host takes when its configuration
// does not say (conf.fleet.delivery.maxBytes): 32 MiB.
const defaultMaxBytes = 32 << 20

// deliveryApply reads, for every NixOS host, its registry settings, or null for
// a host that has no registry: conf.fleet.delivery.url unset, or an inventory
// whose fleet-manager has no such option yet.
const deliveryApply = `cs: builtins.mapAttrs (_: c: let d = c.config.conf.fleet.delivery or null; in ` +
	`if d == null || (d.url or null) == null then null else ` +
	`{ url = d.url; id = d.id or null; windowDays = d.windowDays or 14; maxBytes = d.maxBytes or 33554432; ` +
	`secretsUrl = c.config.conf.secrets.repo.url or null; }) cs`

// deliveryEvalArgs are nix's arguments to read them.
func deliveryEvalArgs(flake string) []string {
	return []string{"eval", "--json", flake + "#nixosConfigurations", "--apply", deliveryApply}
}

// deliveryEval is the command that reads them.
func deliveryEval(flake string) *engine.Command {
	return engine.Cmd("nix", deliveryEvalArgs(flake)...).ReadOnly().Quiet()
}

// parseDeliverySettings reads deliveryEval's answer: the hosts with a registry.
func parseDeliverySettings(out string) (map[string]deliverySettings, error) {
	var all map[string]*deliverySettings
	if err := json.Unmarshal([]byte(out), &all); err != nil {
		return nil, fmt.Errorf("reading which hosts deliver through a registry: %w", err)
	}
	hosts := map[string]deliverySettings{}
	for h, s := range all {
		if s == nil || s.URL == "" {
			continue
		}
		if s.WindowDays == 0 {
			s.WindowDays = defaultWindowDays
		}
		if s.MaxBytes == 0 {
			s.MaxBytes = defaultMaxBytes
		}
		hosts[h] = *s
	}
	return hosts, nil
}

// readDeliverySettings runs deliveryEval, shown, and keeps its answer.
func readDeliverySettings(x *engine.Ctx, flake string) (map[string]deliverySettings, error) {
	res, err := deliveryEval(flake).OK("read which hosts deliver through a registry").Run(x)
	if err != nil {
		return nil, err
	}
	return parseDeliverySettings(res.Stdout)
}

// check says what is wrong with a host's settings, if anything; the host's
// own configuration refuses the same.
func (self deliverySettings) check() error {
	_, ociErr := delivery.ParseOCI(self.URL)
	switch {
	case !delivery.IsOCI(self.URL):
		return fmt.Errorf("conf.fleet.delivery.url %q is not an oci:// address", self.URL)
	case ociErr != nil:
		return fmt.Errorf("conf.fleet.delivery.url: %w", ociErr)
	case !delivery.ValidID(self.ID):
		return errors.New("conf.fleet.delivery.id is not 32 hex digits")
	case self.WindowDays < 1:
		return fmt.Errorf("conf.fleet.delivery.windowDays %d is not a number of days", self.WindowDays)
	}
	return nil
}

// deliveryNow is the time a run signs at; tests set it.
var deliveryNow = func() time.Time { return time.Now() }

// deliveryRun is one run over the hosts that deliver through a registry: the
// maintainer's (signs manifests) or CI's (never signs).
type deliveryRun struct {
	x       *engine.Ctx
	flake   string // the inventory checkout
	origin  string // its origin's address
	signers string // the keys its commits and tags are checked against
	repo    string // the secrets repository, when given
	ci      bool   // CI's run: never signs, skips a host whose manifest is behind
	renew   bool   // sign every manifest anew
	moved   bool   // the hosts named have switched to their new registry (deliver_move.go)
	all     bool   // every host with a registry, and every host with a manifest left
	fetched bool   // the inventory was fetched
	// protocol is how the files go: oci, to the registries (the default); ssh,
	// into each host's inbox; file, to out (deliver_local.go).
	protocol, out string
	// publishing: a host publish took for one with a manifest left, which has
	// none on origin, is no host of the run, rather than skipped.
	publishing bool
	now        time.Time
	hosts      []*deliveryHost

	registries map[string]*delivery.Registry // by oci:// address
	// workflowRepo is the GitHub repository whose deliver workflow this run
	// started, owner/name.
	workflowRepo string
	cleanups     []func()
}

// deliveryHost is one host of a run, and what became of it.
type deliveryHost struct {
	name      string
	settings  deliverySettings
	repo      string           // its secrets repository
	repoAddr  string           // that repository's origin
	config    string           // the inventory's host/<name> tip
	secrets   string           // the secrets repository's host/<name> tip
	users     []delivery.Floor // the listed users' tips, in the order hosts/<name>.yaml lists them
	recipient string           // the host's bundle recipient, which its bundle is encrypted to
	old       *delivery.Tag    // the manifest on origin, checked, or nil
	oldObj    string           // its tag object
	tag       *delivery.Tag    // the manifest this run delivers with
	tagObj    string
	signed    bool   // this run signed tag
	outcome   string // "" while it goes on; skipped, failed, unchanged, delivered
	reason    string
	seq       int
	size      int64
	contentID string
	upload    bool   // its registry holds other content: build and upload
	path      string // where --protocol file wrote its file
	// pending: its manifest was signed, but could not be pushed to origin
	// (deliver_local.go).
	pending bool
	// viaWorkflow: its registry holds other content, and this run has no
	// credentials to push there: the inventory's workflow does it.
	viaWorkflow bool
	// noRegistry: named, without conf.fleet.delivery.url, until the fetch says
	// whether it has a manifest; leaving: it has one, and gets a last
	// delivery (deliver_leave.go).
	noRegistry, leaving bool
	// movingTo: its configuration names this registry, but it still takes
	// its deliveries from the one its manifest names (deliver_move.go).
	movingTo string
}

func (self *deliveryHost) done() bool { return self.outcome != "" }

// skip leaves the host out of the rest of the run, for a reason deliver
// decided on itself.
func (self *deliveryRun) skip(h *deliveryHost, reason string) {
	h.outcome, h.reason = "skipped", reason
	self.x.UI.Skip(h.name + ": " + reason)
}

// fail leaves the host out of the rest of the run, for something that went
// wrong.
func (self *deliveryRun) fail(h *deliveryHost, err error) {
	h.outcome, h.reason = "failed", err.Error()
	self.x.UI.Fail(h.name + ": " + err.Error())
}

// live are the hosts still going.
func (self *deliveryRun) live() []*deliveryHost {
	var out []*deliveryHost
	for _, h := range self.hosts {
		if !h.done() {
			out = append(out, h)
		}
	}
	return out
}

func (self *deliveryRun) window(h *deliveryHost) time.Duration {
	return delivery.Window(h.settings.WindowDays)
}

// gitRead is a read-only git command in dir, shown.
func gitRead(dir string, args ...string) *engine.Command {
	return engine.Cmd("git", append([]string{"-C", dir}, args...)...).ReadOnly().Quiet()
}

// fetchChecked fetches with every object checked, and SSH signatures, as
// the delivery path does everywhere.
func fetchChecked(dir string, refspecs ...string) *engine.Command {
	return gitRead(dir, append([]string{"-c", "fetch.fsckObjects=true", "-c", "gpg.format=ssh",
		"fetch", "-q", "--no-tags", "--prune", "origin"}, refspecs...)...)
}

// addHosts takes the hosts to work on: those named, or with all every host
// that has a registry. A named host without one is skipped, and says why.
func (self *deliveryRun) addHosts(settings map[string]deliverySettings, names []string, all bool) {
	if all {
		names = names[:0]
		for h := range settings {
			names = append(names, h)
		}
		sort.Strings(names)
	}
	for _, n := range names {
		if slices.ContainsFunc(self.hosts, func(h *deliveryHost) bool { return h.name == n }) {
			continue
		}
		h := &deliveryHost{name: n}
		self.hosts = append(self.hosts, h)
		s, ok := settings[n]
		switch {
		case !ok:
			// Unless it has a manifest left, which the fetch tells.
			h.noRegistry = true
		case !delivery.ValidHost(n):
			self.fail(h, fmt.Errorf("%q is not a name a manifest can hold", n))
		default:
			h.settings = s
			if err := s.check(); err != nil {
				self.fail(h, err)
			}
		}
	}
}

// fetchInventory fetches main, the hosts' branches and the delivery tags,
// which land in refs/fleet/delivery/, apart from your own tags, as origin
// has them.
func (self *deliveryRun) fetchInventory() error {
	hosts := self.live()
	if len(hosts) == 0 && !self.all {
		return nil
	}
	if _, err := fetchChecked(self.flake, "+refs/heads/main:refs/remotes/origin/main",
		"+refs/heads/host/*:refs/remotes/origin/host/*", "+refs/tags/delivery/*:refs/fleet/delivery/*").OK("fetched main, the hosts' branches and their manifests").Run(self.x); err != nil {
		if self.oci() || self.x.Context.Err() != nil {
			return err
		}
		self.x.UI.Note("could not fetch from the inventory's origin (" + err.Error() + "): this run delivers what the checkout has.")
	}
	self.fetched = true
	self.findLeaving()
	return nil
}

// readConfig takes each host's branch of the inventory. The maintainer's run
// checks it first, as publish does: signed by a key you trust, and following
// the commit you trusted last.
func (self *deliveryRun) readConfig() {
	for _, h := range self.live() {
		ref := "refs/remotes/origin/host/" + h.name
		c, err := fleetmgr.CommitOf(self.x, self.flake, ref)
		if err != nil {
			self.fail(h, fmt.Errorf("origin has no host/%s of the inventory: publish it first (fleetmgr inventory publish %s)", h.name, h.name))
			continue
		}
		if !self.ci {
			if _, err := gitRead(self.flake, "-c", "gpg.ssh.allowedSignersFile="+self.signers, "verify-commit", c).
				Explain(func(engine.Result) string {
					return "the newest commit of host/" + h.name + " is not signed by a key you trust (" + self.signers + ")"
				}).OK("host/" + h.name + " is signed by a key you trust").Run(self.x); err != nil {
				self.fail(h, err)
				continue
			}
			if err := fleetmgr.CheckTrusted(self.x, self.flake, self.origin, "host/"+h.name, c); err != nil {
				self.fail(h, err)
				continue
			}
		}
		h.config = c
	}
}

// secretsRepoOf is where a host's secrets come from: --repo, else the tool's
// own clone of its conf.secrets.repo.url, else FLEETMGR_SECRETS_REPO.
func (self *deliveryRun) secretsRepoOf(h *deliveryHost) (string, error) {
	if self.repo != "" {
		return self.repo, nil
	}
	if h.settings.SecretsURL != "" {
		if p, err := fleetmgr.ClonePath(h.settings.SecretsURL); err == nil && fileExists(p) {
			return p, nil
		}
	}
	if v := os.Getenv("FLEETMGR_SECRETS_REPO"); v != "" {
		return v, nil
	}
	return "", fmt.Errorf("no clone of its secrets repository (%s): add one with fleetmgr repo add, or give --repo", orUnset(h.settings.SecretsURL))
}

func orUnset(s string) string {
	if s == "" {
		return "conf.secrets.repo.url is not set"
	}
	return s
}

// readSecrets fetches each host's branch of the secrets repository and its
// users' branches, and reads what the manifest needs from them: the tips, the
// users the host's file lists, and the host's bundle recipient. The age
// recipient in the same record must be one the host's file is encrypted to.
func (self *deliveryRun) readSecrets() {
	byRepo := map[string][]*deliveryHost{}
	var repos []string
	for _, h := range self.live() {
		repo, err := self.secretsRepoOf(h)
		if err != nil {
			self.fail(h, err)
			continue
		}
		h.repo = repo
		if _, ok := byRepo[repo]; !ok {
			repos = append(repos, repo)
		}
		byRepo[repo] = append(byRepo[repo], h)
	}
	for _, repo := range repos {
		hosts := byRepo[repo]
		_, err := fetchChecked(repo, "+refs/heads/host/*:refs/remotes/origin/host/*", "+refs/heads/user/*:refs/remotes/origin/user/*").OK("fetched the hosts' and the users' branches of " + repo).Run(self.x)
		if err != nil && !self.oci() && self.x.Context.Err() == nil {
			self.x.UI.Note("could not fetch from the origin of " + repo + " (" + err.Error() + "): this run delivers what the clone has.")
			err = nil
		}
		addr := ""
		if err == nil {
			addr, err = fleetmgr.OriginOf(self.x, repo)
		}
		for _, h := range hosts {
			if err != nil {
				self.fail(h, err)
				continue
			}
			h.repoAddr = addr
			if err := self.readHostSecrets(h); errors.Is(err, errNoBundleKey) {
				self.skip(h, fmt.Sprintf(noBundleKeyReason, h.name))
			} else if errors.Is(err, errLeavingWithoutKeys) {
				self.skip(h, fmt.Sprintf(leavingWithoutKeysReason, h.name))
			} else if err != nil {
				self.fail(h, err)
			}
		}
	}
}

// noBundleKeyReason, with the host's name, is why a host whose enrollment record has no
// bundle_recipient is skipped; errNoBundleKey is how readHostSecrets says so.
const noBundleKeyReason = "its enrollment record names no bundle key: run fleetmgr host enroll %s to add one"

var errNoBundleKey = errors.New("its enrollment record names no bundle key")

// leavingWithoutKeysReason, with the host's name, is why a host moving back to
// the forge whose enrollment record names no deploy key gets no last
// delivery; errLeavingWithoutKeys is how readHostSecrets says so.
const leavingWithoutKeysReason = "it no longer sets conf.fleet.delivery.url, so its last delivery would move it to the forge, " +
	"but its enrollment record names no deploy keys to fetch from there with: fleetmgr host enroll %[1]s --forge makes and registers them first, then sends it"

var errLeavingWithoutKeys = errors.New("its enrollment record names no deploy keys")

func (self *deliveryRun) readHostSecrets(h *deliveryHost) error {
	c, err := fleetmgr.CommitOf(self.x, h.repo, "refs/remotes/origin/host/"+h.name)
	if err != nil {
		return fmt.Errorf("origin has no host/%s of the secrets: enroll it first", h.name)
	}
	if !self.ci {
		// Hosts check the secrets' commits against the inventory's keys.
		if _, err := gitRead(h.repo, "-c", "gpg.ssh.allowedSignersFile="+self.signers, "verify-commit", c).
			Explain(func(engine.Result) string {
				return "the newest commit of host/" + h.name + " of the secrets is not signed by a key you trust (" + self.signers + ")"
			}).OK("host/" + h.name + " of the secrets is signed by a key you trust").Run(self.x); err != nil {
			return err
		}
		if err := fleetmgr.CheckTrusted(self.x, h.repo, h.repoAddr, "host/"+h.name, c); err != nil {
			return err
		}
	}
	h.secrets = c
	show := func(path string) (string, error) {
		res, err := fleetmgr.GitIn(self.x, h.repo, "show", c+":"+path)
		if err != nil {
			return "", fmt.Errorf("host/%s of the secrets has no %s", h.name, path)
		}
		return res.Stdout, nil
	}
	doc, err := show("enroll")
	if err != nil {
		return err
	}
	e, err := secrets.ParseEnrollment(doc)
	if err != nil {
		return err
	}
	if e.Host != h.name || !agePattern.MatchString(e.AgeRecipient) {
		return fmt.Errorf("enroll on host/%s of the secrets is not %s's enrollment record with an age recipient", h.name, h.name)
	}
	file, err := show("hosts/" + h.name + ".yaml")
	if err != nil {
		return err
	}
	recipients, err := secrets.RecipientsIn(file)
	if err != nil {
		return fmt.Errorf("hosts/%s.yaml: %w", h.name, err)
	}
	// A stale enrollment record must not send the bundle to the wrong key.
	if !slices.Contains(recipients, e.AgeRecipient) {
		return fmt.Errorf("the recipient of enroll on host/%s, %s, is not one hosts/%s.yaml is encrypted to: re-key or re-enroll the host first",
			h.name, secrets.ShortRecipient(e.AgeRecipient), h.name)
	}
	if err := secrets.CheckBundleRecipient(e.BundleRecipient, e.AgeRecipient); err != nil {
		return fmt.Errorf("enroll on host/%s of the secrets: %w", h.name, err)
	}
	if e.BundleRecipient == "" {
		return errNoBundleKey
	}
	// A host moving back to the forge fetches from there with its deploy
	// keys: without them its last delivery would leave it with nothing to
	// fetch with.
	if h.leaving && e.DeployKey == "" {
		return errLeavingWithoutKeys
	}
	h.recipient = e.BundleRecipient
	users, err := secrets.ListedUsers(file)
	if err != nil {
		return fmt.Errorf("hosts/%s.yaml: %w", h.name, err)
	}
	h.users = nil
	for _, u := range users {
		if !delivery.ValidHost(u) {
			return fmt.Errorf("hosts/%s.yaml lists %q, which is not a name a manifest can hold", h.name, u)
		}
		tip, err := fleetmgr.CommitOf(self.x, h.repo, "refs/remotes/origin/user/"+u)
		if err != nil {
			return fmt.Errorf("hosts/%s.yaml lists %s, but origin has no user/%s", h.name, u, u)
		}
		h.users = append(h.users, delivery.Floor{User: u, Commit: tip})
	}
	return nil
}

// agePattern is an age recipient.
var agePattern = userAgePattern

// readTags reads the manifest each host has on origin, if any: it must be
// signed by a key you trust, and be this host's.
func (self *deliveryRun) readTags() {
	for _, h := range self.live() {
		ref := "refs/fleet/delivery/" + h.name
		obj, err := engine.Silently(self.x, nil, "git", "-C", self.flake, "rev-parse", "-q", "--verify", ref)
		if err != nil || obj == "" {
			continue
		}
		if err := self.checkTag(h, ref); err != nil {
			why := fmt.Sprintf("delivery/%s on origin is not a manifest you can build on: %v. Look at it with git -C %s cat-file tag %s; "+
				"to start afresh, delete it (git -C %s push origin :refs/tags/delivery/%s) and run this again", h.name, err, self.flake, ref, self.flake, h.name)
			self.fail(h, errors.New(why))
			continue
		}
		h.oldObj = obj
		h.old = h.tag
		h.tag = nil
	}
	// A manifest an earlier run signed and could not push comes first
	// (deliver_local.go).
	for _, h := range self.live() {
		self.readPending(h)
	}
}

// checkTag verifies the tag at ref, reads it as h's manifest, and keeps it as
// h.tag.
func (self *deliveryRun) checkTag(h *deliveryHost, ref string) error {
	if _, err := gitRead(self.flake, "-c", "gpg.ssh.allowedSignersFile="+self.signers, "-c", "gpg.format=ssh", "verify-tag", ref).
		Explain(func(engine.Result) string { return "it is not signed by a key you trust (" + self.signers + ")" }).
		OK("delivery/" + h.name + " is signed by a key you trust").Run(self.x); err != nil {
		return err
	}
	res, err := fleetmgr.GitIn(self.x, self.flake, "cat-file", "tag", ref)
	if err != nil {
		return fmt.Errorf("git cat-file tag %s: %w", ref, err)
	}
	t, err := delivery.ParseTag(res.Stdout)
	if err != nil {
		return err
	}
	if t.Manifest.Host != h.name {
		return fmt.Errorf("it holds the manifest of %s", t.Manifest.Host)
	}
	h.tag = &t
	return nil
}

// manifests checks, or makes, each host's manifest. The maintainer's run
// signs a new one when a tip moved, the settings changed, --renew asks, or
// the one there runs out within half a window; CI's run never signs, and
// skips a host whose manifest does not match the tips.
func (self *deliveryRun) manifests() error {
	for _, h := range self.live() {
		var err error
		switch {
		case h.leaving:
			err = self.manifestLeaving(h)
		case self.ci:
			self.manifestCI(h)
		default:
			err = self.manifestMaintainer(h)
		}
		if err != nil {
			if errors.Is(err, engine.ErrStopped) || self.x.Context.Err() != nil {
				return err
			}
			self.fail(h, err)
		}
	}
	return nil
}

func floorOf(m delivery.Manifest, user string) string {
	for _, u := range m.Users {
		if u.User == user {
			return u.Commit
		}
	}
	return ""
}

// rewritten is the first user whose tip does not descend from its floor in
// the manifest, as a reason, or "".
func (self *deliveryRun) rewritten(h *deliveryHost, m delivery.Manifest) (string, error) {
	for _, u := range h.users {
		floor := floorOf(m, u.User)
		if floor == "" {
			continue
		}
		ok, err := fleetmgr.Follows(self.x, h.repo, floor, u.Commit)
		if err != nil {
			return "", err
		}
		if !ok {
			return fmt.Sprintf("user/%s at %s does not descend from %s, its floor in the manifest: the branch was rewritten", u.User, u.Commit, floor), nil
		}
	}
	return "", nil
}

func (self *deliveryRun) manifestMaintainer(h *deliveryHost) error {
	window := self.window(h)
	var why []string
	if h.old == nil {
		why = append(why, "it has no manifest yet")
	} else {
		m := h.old.Manifest
		bad, err := self.rewritten(h, m)
		if err != nil {
			return err
		}
		if bad != "" {
			self.skip(h, bad+", so its manifest stays as it is; look at it with the user before going on")
			return nil
		}
		add := func(cond bool, reason string) {
			if cond {
				why = append(why, reason)
			}
		}
		add(m.ID != h.settings.ID, "its conf.fleet.delivery.id changed")
		add(m.Store != h.settings.URL, "its conf.fleet.delivery.url changed")
		add(m.Config != h.config, "host/"+h.name+" of the inventory moved")
		add(m.Secrets != h.secrets, "host/"+h.name+" of the secrets moved")
		add(!slices.Equal(m.Users, h.users), "its users' branches moved")
		add(self.renew, "--renew")
		add(!self.now.Before(m.NotAfter.Add(-window/2)), "it runs out within half a window, at "+delivery.FormatTime(m.NotAfter))
		add(h.old.TooLong(window), "its window is longer than twice the fleet's")
	}
	if len(why) == 0 {
		h.tag, h.signed = h.old, false
		h.tagObj = h.oldObj
		self.x.UI.OK(h.name + ": its manifest names the tips, good until " + delivery.FormatTime(h.old.Manifest.NotAfter))
		return nil
	}
	return self.sign(h, strings.Join(why, "; "))
}

func (self *deliveryRun) manifestCI(h *deliveryHost) {
	if h.old == nil {
		self.skip(h, "it has no manifest yet; the maintainer's host deliver signs one")
		return
	}
	m := h.old.Manifest
	switch {
	case m.ID != h.settings.ID || m.Store != h.settings.URL:
		self.skip(h, "its manifest names another id or registry than its configuration; the maintainer's host deliver signs a new one")
		return
	case m.Config != h.config:
		self.skip(h, fmt.Sprintf("its manifest names config %s, but host/%s of the inventory is at %s; the maintainer's host deliver signs a new one",
			fleetmgr.Short(m.Config), h.name, fleetmgr.Short(h.config)))
		return
	case m.Secrets != h.secrets:
		self.skip(h, fmt.Sprintf("its manifest names secrets %s, but host/%s of the secrets is at %s; the maintainer's host deliver signs a new one",
			fleetmgr.Short(m.Secrets), h.name, fleetmgr.Short(h.secrets)))
		return
	case !self.now.Before(m.NotAfter):
		self.skip(h, "its manifest ran out at "+delivery.FormatTime(m.NotAfter)+"; the maintainer's host deliver --renew signs a new one")
		return
	}
	var names, listed []string
	for _, u := range m.Users {
		names = append(names, u.User)
	}
	for _, u := range h.users {
		listed = append(listed, u.User)
	}
	if !slices.Equal(names, listed) {
		self.skip(h, "its manifest lists other users than hosts/"+h.name+".yaml; the maintainer's host deliver signs a new one")
		return
	}
	bad, err := self.rewritten(h, m)
	if err != nil {
		self.fail(h, err)
		return
	}
	if bad != "" {
		self.skip(h, bad+"; hosts would refuse it")
		return
	}
	h.tag, h.signed, h.tagObj = h.old, false, h.oldObj
	self.x.UI.OK(h.name + ": its manifest names the tips, good until " + delivery.FormatTime(m.NotAfter))
}

// sign writes and signs the host's manifest, checks it as the hosts will,
// and pushes it: the only forced push of delivery, of this one tag, and only
// over the tag this run read.
func (self *deliveryRun) sign(h *deliveryHost, why string) error {
	m := delivery.Manifest{Host: h.name, ID: h.settings.ID, Store: h.settings.URL, Config: h.config, Secrets: h.secrets,
		Users: h.users, NotAfter: self.now.Add(self.window(h))}
	text, err := m.Text()
	if err != nil {
		return err
	}
	x := self.x
	x.UI.Text(h.name + ": a new manifest, since " + why + ":\n  " + strings.ReplaceAll(strings.TrimSuffix(text, "\n"), "\n", "\n  "))
	x.Values["manifest_text"] = text
	tag := delivery.TagPrefix + h.name
	if _, err := engine.Cmd("git", "-C", self.flake, "tag", "-s", "-f", "--cleanup=verbatim", "-F", "-", tag, m.Config).
		Env("GIT_COMMITTER_DATE=@" + strconv.FormatInt(self.now.Unix(), 10) + " +0000").
		StdinFrom("manifest_text").StdinNote("the manifest").Quiet().OK("signed " + tag).Run(x); err != nil {
		return err
	}
	if x.Options.DryRun {
		h.outcome, h.reason = "dry", "dry run: its manifest would be signed and pushed"
		return nil
	}
	if err := self.checkTag(h, "refs/tags/"+tag); err != nil {
		return fmt.Errorf("the manifest just signed does not check: %w", err)
	}
	if got := h.tag; !got.Tagger.Equal(self.now) || !manifestsEqual(got.Manifest, m) {
		return errors.New("the manifest just signed is not the one written")
	}
	obj, err := engine.Silently(x, nil, "git", "-C", self.flake, "rev-parse", "refs/tags/"+tag)
	if err != nil {
		return err
	}
	stale := false
	if _, err := engine.Cmd("git", "-C", self.flake, "push", "--force-with-lease=refs/tags/"+tag+":"+h.oldObj, "origin",
		"refs/tags/"+tag+":refs/tags/"+tag).
		Explain(func(res engine.Result) string {
			if strings.Contains(res.Stderr, "stale info") {
				stale = true
				return "origin's " + tag + " changed since this run fetched it: run this again"
			}
			return ""
		}).OK("pushed " + tag).Run(x); err != nil {
		// Over SSH or to a file, the host need not wait for origin.
		if self.oci() || stale || x.Context.Err() != nil {
			return err
		}
		return self.keepPending(h, obj, err)
	}
	if _, err := gitRead(self.flake, "update-ref", "refs/fleet/delivery/"+h.name, obj).OK("noted it as origin's").Run(x); err != nil {
		return err
	}
	h.tagObj, h.signed = obj, true
	return nil
}

func manifestsEqual(a, b delivery.Manifest) bool {
	return a.Host == b.Host && a.ID == b.ID && a.Store == b.Store && a.Config == b.Config && a.Secrets == b.Secrets &&
		slices.Equal(a.Users, b.Users) && a.NotAfter.Equal(b.NotAfter)
}

// fetchAll is the run up to the manifests: the tips fetched and read.
func (self *deliveryRun) fetchAll() error {
	if err := self.fetchInventory(); err != nil {
		return err
	}
	self.readConfig()
	self.readSecrets()
	self.readTags()
	self.findMoving()
	return nil
}

// makeManifests is the run up to the manifests: the tips fetched and read,
// and each host's manifest checked or made.
func (self *deliveryRun) makeManifests() error {
	if err := self.fetchAll(); err != nil {
		return err
	}
	return self.manifests()
}

// deliveryRepoInput is publish's --repo: the secrets repository, which a
// host that delivers through a registry needs for its manifest.
var deliveryRepoInput = engine.Input{
	Name: "repo", Prompt: "Secrets repository", Optional: true,
	Help: "For hosts that deliver through a registry: your clone of the secrets repository, or its name (fleetmgr repo list); " +
		"by default the tool's own clone of the hosts' conf.secrets.repo.url, then FLEETMGR_SECRETS_REPO",
	Resolve: func(x *engine.Ctx, v string) (string, error) { return fleetmgr.ResolveName(x, "repo", v) },
}

// deliverPublishedStep signs and pushes the manifests of the hosts publish
// published that deliver through a registry. It is left out of the run when none
// of them does; whether one does is read before the run starts, unless the
// inventory was given by name, whose clone moves first.
var deliverPublishedStep = engine.Step{
	Title: "Deliver the hosts that fetch from a registry",
	Why: "A host whose conf.fleet.delivery.url is set takes only what a manifest you signed for it names, the tag delivery/<host>: " +
		"its branch, its branch of the secrets, and its users' branches as they are now or later. " +
		"As fleetmgr host deliver does: a manifest that no longer names the tips, or runs out within half its window, is signed anew and pushed, " +
		"and each host whose registry holds something else gets its bundle, encrypted to its bundle key alone. " +
		"A user's branch that was rewritten keeps the manifest as it is, and says so.",
	Hide: func(x *engine.Ctx) bool {
		if x.Value("flake_name") != "" {
			return false
		}
		out, err := engine.Silently(x, nil, "nix", deliveryEvalArgs(x.Value("flake"))...)
		if err != nil {
			return false
		}
		s, err := parseDeliverySettings(out)
		if err != nil {
			return false
		}
		x.Values["delivery_settings"] = out
		return len(publishedDeliveryHosts(x, s)) == 0
	},
	Do: engine.Func(deliverPublished),
}

// publishedDeliveryHosts are the hosts this publish works on that have a
// registry, or have a manifest left from one in the checkout, and may get a last
// delivery (deliver_leave.go), sorted.
func publishedDeliveryHosts(x *engine.Ctx, settings map[string]deliverySettings) []string {
	left := map[string]bool{}
	// As origin had them at the last fetch: a run fetches again before it
	// takes any.
	out, _ := exec.CommandContext(x.Context, "git", "-C", x.Value("flake"), "for-each-ref", "--format=%(refname:lstrip=3)", "refs/fleet/delivery/").Output()
	for _, h := range strings.Fields(string(out)) {
		left[h] = true
	}
	var hosts []string
	if named := strings.Fields(x.Value("host")); len(named) > 0 {
		for _, h := range named {
			if _, ok := settings[h]; ok || left[h] {
				hosts = append(hosts, h)
			}
		}
	} else {
		for h := range settings {
			hosts = append(hosts, h)
		}
		for h := range left {
			hosts = append(hosts, h)
		}
	}
	sort.Strings(hosts)
	return slices.Compact(hosts)
}

func deliverPublished(x *engine.Ctx) error {
	var settings map[string]deliverySettings
	var err error
	if out := x.Value("delivery_settings"); out != "" {
		settings, err = parseDeliverySettings(out)
	} else {
		settings, err = readDeliverySettings(x, x.Value("flake"))
	}
	if err != nil {
		return err
	}
	hosts := publishedDeliveryHosts(x, settings)
	if len(hosts) == 0 {
		x.UI.OK("no host published here delivers through a registry")
		return nil
	}
	r := &deliveryRun{x: x, flake: x.Value("flake"), origin: x.Value("origin"), signers: x.Value("signers"),
		repo: x.Value("repo"), now: deliveryNow().UTC().Truncate(time.Second), publishing: true}
	r.addHosts(settings, hosts, false)
	defer r.cleanup()
	err = r.deliverHosts()
	// Publish exits as it always has, 1 for any problem; only deliver
	// itself has a status of its own for a host skipped.
	if e := (*ExitError)(nil); errors.As(err, &e) {
		return e.Err
	}
	return err
}
