package flows

// fleetmgr host deliver --protocol ssh and --protocol file: the escape hatch
// when a registry fails. The file is the one a registry would hold, built
// and encrypted the same way (host_deliver.go), and a host checks it the same
// way. With ssh it goes, as support over SSH, into the host's inbox, which
// only root can write to, and the host's sync is started: it reads the file
// with no network (modules/linux/fleet/delivery-step.nix). With file it is
// written to a directory as <id>.age.
//
// Neither needs the registry, nor, once the clones have the commits, the
// forge: a fetch that fails uses what the clones have, and a manifest that
// cannot be pushed to origin is delivered all the same and kept as pending,
// in refs/fleet/pending/<host>. The next host deliver, of any protocol,
// pushes it first.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fsx"
)

// hostInbox is where a host takes a file from before it asks its registry;
// hostDeliveryRecord is its freshness record.
const (
	hostInbox          = "/var/lib/fleet-sync/delivery/inbox"
	hostDeliveryRecord = "/var/lib/fleet-sync/delivery/last"
)

// oci says whether the run goes through the registries: --protocol oci, or a
// run started from Go without a protocol, as publish's.
func (self *deliveryRun) oci() bool { return self.protocol == "" || self.protocol == "oci" }

// overRegistry is when, only for a run through the registries.
func overRegistry(when func(*engine.Ctx) (bool, string)) func(*engine.Ctx) (bool, string) {
	return func(x *engine.Ctx) (bool, string) {
		if r := runOf(x); !r.oci() {
			return false, "--protocol " + r.protocol + " does not use the registry"
		}
		return when(x)
	}
}

// byProtocol is when, only for a run with --protocol p.
func byProtocol(p string, when func(*engine.Ctx) (bool, string)) func(*engine.Ctx) (bool, string) {
	return func(x *engine.Ctx) (bool, string) {
		if r := runOf(x); r.protocol != p {
			return false, "only with --protocol " + p
		}
		return when(x)
	}
}

// writeFiles builds each host's file and writes it to --out as <id>.age.
func (self *deliveryRun) writeFiles() error {
	x := self.x
	if x.Options.DryRun {
		for _, h := range self.live() {
			h.outcome, h.reason = "dry", "dry run: its file would be built and written to "+self.out
		}
		x.UI.Skip("dry run: nothing is built or written")
		return nil
	}
	if info, err := os.Stat(self.out); err != nil || !info.IsDir() {
		return fmt.Errorf("--out %s is not a directory", self.out)
	}
	for _, h := range self.live() {
		body, err := self.build(h)
		if err == nil {
			err = fsx.WriteFile(filepath.Join(self.out, h.settings.ID+".age"), body, 0o600)
		}
		if err != nil {
			if x.Context.Err() != nil || errors.Is(err, engine.ErrStopped) {
				return err
			}
			self.fail(h, err)
			continue
		}
		h.outcome, h.path, h.size = "written", filepath.Join(self.out, h.settings.ID+".age"), int64(len(body))
		x.UI.OK(fmt.Sprintf("%s: wrote %s, %d bytes", h.name, h.path, h.size))
	}
	return nil
}

// sendAll builds each host's file, sends it into the host's inbox, and has
// the host take it. A host that fails does not stop the others.
func (self *deliveryRun) sendAll() error {
	x := self.x
	if x.Options.DryRun {
		for _, h := range self.live() {
			h.outcome, h.reason = "dry", "dry run: its file would be built and sent to it over SSH"
		}
		x.UI.Skip("dry run: nothing is built or sent")
		return nil
	}
	for _, h := range self.live() {
		body, err := self.build(h)
		if err == nil {
			err = self.send(h, body)
		}
		if err != nil {
			if x.Context.Err() != nil || errors.Is(err, engine.ErrStopped) {
				return err
			}
			self.fail(h, err)
			continue
		}
		h.outcome, h.size = "sent", int64(len(body))
	}
	return nil
}

// send copies body into h's inbox as support, starts its sync, and checks
// that the host took this file and runs the configuration it names.
func (self *deliveryRun) send(h *deliveryHost, body []byte) error {
	x := self.x
	// The host's values are the flow's own for the length of the send, as
	// for publish --sync.
	saved := map[string]string{}
	for _, k := range []string{"host", "address", "user"} {
		saved[k] = x.Values[k]
	}
	defer func() {
		for k, v := range saved {
			x.Values[k] = v
		}
		delete(x.Values, "delivery_file")
	}()
	x.Values["host"], x.Values["address"], x.Values["user"] = h.name, h.name, "support"
	x.UI.Text(h.name + ":")

	res, err := hostReachProbe.Cmd.RunQuiet(x)
	if err != nil {
		return err
	}
	detail, err := hostReachProbe.Expect(res.Stdout)
	if err != nil {
		return err
	}
	x.UI.OK("support at " + h.name + ": " + detail)

	// Root takes it whole or not at all: a file beside it, moved into place.
	limit := h.settings.MaxBytes
	if limit <= 0 {
		limit = defaultMaxBytes
	}
	script := fmt.Sprintf("sudo -n sh -c 'umask 077; "+
		"head -c %[2]d > %[1]s/.incoming && mv -f %[1]s/.incoming %[1]s/%[3]s.age'", hostInbox, limit+1, h.settings.ID)
	x.Values["delivery_file"] = string(body)
	if _, err := fleetmgr.OnHost(script).StdinFrom("delivery_file").StdinNote("its file").
		OK(fmt.Sprintf("copied its file, %d bytes, into its inbox", len(body))).Run(x); err != nil {
		return err
	}

	if err := startHostSync(x); err != nil {
		return err
	}

	// Took it: its freshness record names this file, from the inbox.
	res, err = fleetmgr.OnHost("sudo -n cat " + hostDeliveryRecord).RunQuiet(x)
	if err != nil {
		return fmt.Errorf("reading its freshness record: %w", err)
	}
	record := map[string]string{}
	for _, line := range strings.Split(res.Stdout, "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			record[k] = v
		}
	}
	sum := sha256.Sum256(body)
	if want := `"` + hex.EncodeToString(sum[:]) + `"`; record["etag"] != want || record["source"] != "local" {
		showSyncLog(x)
		return fmt.Errorf("%s did not take the file: its freshness record names another; the log above says why", h.name)
	}
	x.UI.OK(fmt.Sprintf("it took the file: signed %s, good until %s", record["tagger_date"], record["not_after"]))
	return checkRunning(x, "", h.config, "the configuration its delivery names")
}

// readPending pushes the manifest an earlier run signed for h and could not
// push, if there is one and it is newer than origin's, and makes it the one
// this run builds on. Pushed, it is origin's; if it still cannot be pushed,
// a run through the registries stops for the host, since CI would build on
// the older one, and a run over SSH or to a file goes on with it.
func (self *deliveryRun) readPending(h *deliveryHost) {
	x, ref := self.x, "refs/fleet/pending/"+h.name
	obj, err := engine.Silently(x, nil, "git", "-C", self.flake, "rev-parse", "-q", "--verify", ref)
	if err != nil || obj == "" {
		return
	}
	drop := func() {
		_, _ = fleetmgr.GitRead(self.flake, "update-ref", "-d", ref).OK("dropped " + ref).Run(x)
	}
	origin := h.tag
	err = self.checkTag(h, ref)
	pending := h.tag
	h.tag = origin
	if err != nil {
		self.fail(h, fmt.Errorf("the manifest an earlier run signed and could not push, %s, does not check: %w. "+
			"Look at it with git -C %s cat-file tag %s; to drop it, git -C %s update-ref -d %s", ref, err, self.flake, ref, self.flake, ref))
		return
	}
	if h.old != nil && !pending.Tagger.After(h.old.Tagger) {
		x.UI.Note(h.name + ": origin's delivery/" + h.name + " is as new as the manifest an earlier run signed and could not push, which is dropped.")
		drop()
		return
	}
	tag := delivery.TagPrefix + h.name
	if x.Options.DryRun {
		x.UI.Skip("dry run: " + tag + ", signed " + delivery.FormatTime(pending.Tagger) + " by an earlier run, would be pushed to origin")
	} else if _, err := engine.Cmd("git", "-C", self.flake, "push", "--force-with-lease=refs/tags/"+tag+":"+h.oldObj, "origin",
		obj+":refs/tags/"+tag).OK("pushed " + tag + ", which an earlier run signed and could not push").Run(x); err != nil {
		if x.Context.Err() != nil {
			return
		}
		if self.oci() {
			self.fail(h, fmt.Errorf("could not push %s, which an earlier run signed and delivered without the registry: %w. "+
				"CI would build on the older one on origin, so this host waits until it can be pushed", tag, err))
			return
		}
		x.UI.Note(h.name + ": " + tag + ", which an earlier run signed, still cannot be pushed to origin: this run builds on it, and it stays pending.")
		h.pending = true
	} else {
		if _, err := fleetmgr.GitRead(self.flake, "update-ref", "refs/fleet/delivery/"+h.name, obj).OK("noted it as origin's").Run(x); err != nil {
			self.fail(h, err)
			return
		}
		drop()
	}
	h.old, h.oldObj = pending, obj
}

// keepPending is sign's way out when origin cannot take the manifest just
// signed, with --protocol ssh or file: the host gets it all the same, and the
// next host deliver pushes it.
func (self *deliveryRun) keepPending(h *deliveryHost, obj string, pushErr error) error {
	x := self.x
	if _, err := fleetmgr.GitRead(self.flake, "update-ref", "refs/fleet/pending/"+h.name, obj).OK("kept it as pending").Run(x); err != nil {
		return err
	}
	x.UI.Note(fmt.Sprintf("%s: could not push delivery/%s to origin (%v). It is delivered all the same, "+
		"and the next host deliver pushes it first; until then CI builds on the older one, which the host does not take back.", h.name, h.name, pushErr))
	h.tagObj, h.signed, h.pending = obj, true, true
	return nil
}

// pendingNote is what a host's line adds when its manifest is not on origin.
func (self *deliveryRun) pendingNote(h *deliveryHost) string {
	if !h.pending {
		return ""
	}
	return "; its manifest is not on origin yet: the next host deliver pushes it"
}
