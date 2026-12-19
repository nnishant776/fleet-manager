package flows

// fleetmgr host deliver for a host whose conf.fleet.delivery.url is an oci://
// registry (PR 3 of the OCI delivery plan): its bundle is a version of the
// tag named after its id, in one repository for every host. Who pushes:
// host deliver --ci in the inventory's workflow, with GITHUB_ACTOR and
// GITHUB_TOKEN for ghcr.io (packages: write); a run with
// FLEETMGR_REGISTRY_USERNAME and FLEETMGR_REGISTRY_PASSWORD set (a LAN
// registry); a run without credentials to a registry that asks for none.
// When the registry asks for credentials the maintainer's run does not
// have, as GitHub's does, it starts the inventory's workflow through GitHub's
// API, which pushes; the manifests are signed and pushed as always first.
// Credentials come from the environment only, never from Docker's
// configuration or a helper, and are never shown.

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/forge"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/run"
)

// githubRegistry is the one registry GitHub Actions' GITHUB_TOKEN is sent
// to; tests set it.
var githubRegistry = "ghcr.io"

// deliverWorkflow is the inventory's workflow that runs host deliver --ci.
const deliverWorkflow = "deliver.yml"

// registryCredentials are what a run pushes to the registry (host[:port])
// with: in CI, GITHUB_ACTOR and GITHUB_TOKEN for GitHub's registry and no
// other; otherwise FLEETMGR_REGISTRY_USERNAME and FLEETMGR_REGISTRY_PASSWORD.
// nil, with no error, when there are none. source names where they came
// from, never what they are.
func registryCredentials(ci bool, registry string) (creds *delivery.Credentials, source string, err error) {
	if ci && registry == githubRegistry {
		if actor, token := os.Getenv("GITHUB_ACTOR"), os.Getenv("GITHUB_TOKEN"); actor != "" && token != "" {
			return &delivery.Credentials{Username: actor, Password: token}, "GITHUB_ACTOR and GITHUB_TOKEN", nil
		}
	}
	user, pass := os.Getenv("FLEETMGR_REGISTRY_USERNAME"), os.Getenv("FLEETMGR_REGISTRY_PASSWORD")
	switch {
	case user != "" && pass != "":
		return &delivery.Credentials{Username: user, Password: pass}, "FLEETMGR_REGISTRY_USERNAME and FLEETMGR_REGISTRY_PASSWORD", nil
	case user != "" || pass != "":
		return nil, "", errors.New("only one of FLEETMGR_REGISTRY_USERNAME and FLEETMGR_REGISTRY_PASSWORD is set: set both, or neither")
	}
	return nil, "", nil
}

// registryOf is the client for a host's registry, with the run's
// credentials for it, or none.
func (self *deliveryRun) registryOf(addr string) (*delivery.Registry, error) {
	if c, ok := self.registries[addr]; ok {
		return c, nil
	}
	a, err := delivery.ParseOCI(addr)
	if err != nil {
		return nil, err
	}
	creds, source, err := registryCredentials(self.ci, a.Registry)
	if err != nil {
		return nil, err
	}
	c, err := delivery.NewRegistry(deliveryHTTP(), addr, creds)
	if err != nil {
		return nil, err
	}
	noteRetries(self.x, c)
	if creds != nil {
		self.x.UI.OK(a.Registry + ": pushing with the credentials in " + source)
	}
	if self.registries == nil {
		self.registries = map[string]*delivery.Registry{}
	}
	self.registries[addr] = c
	return c, nil
}

// noCredentials is why CI cannot push to a registry.
func noCredentials(registry string) error {
	return fmt.Errorf("no credentials to push to %s: the inventory's workflow passes GITHUB_TOKEN, with packages: write, for %s; "+
		"for another registry, set FLEETMGR_REGISTRY_USERNAME and FLEETMGR_REGISTRY_PASSWORD", registry, githubRegistry)
}

// checkRegistry reads each host's tag at the registry: the same content id
// is unchanged; a version under a newer manifest than this one is left
// alone, and the host skipped (the registry's 409); anything else is to push.
// Without credentials the read is anonymous, as a host's.
func (self *deliveryRun) checkRegistry(addr string, hosts []*deliveryHost) error {
	x := self.x
	c, err := self.registryOf(addr)
	if err != nil {
		for _, h := range hosts {
			self.fail(h, err)
		}
		return nil
	}
	n := 0
	for _, h := range hosts {
		x.UI.Command("GET " + c.Address.ManifestURL(h.settings.ID) + "   # " + h.name)
		cur, err := c.Current(x.Context, h.settings.ID)
		switch {
		case err != nil && x.Context.Err() != nil:
			return err
		case errors.Is(err, delivery.ErrCredentialsNeeded):
			self.needsCredentials(h, c, err)
			if !h.done() {
				n++
			}
		case err != nil:
			self.fail(h, fmt.Errorf("asking %s: %w", c.Address.Registry, err))
		case cur != nil && cur.ContentID == h.contentID:
			h.outcome = "unchanged"
		case cur != nil && h.tag.Tagger.Before(cur.ManifestTime):
			self.skip(h, behindReason(cur, h))
		default:
			h.upload = true
			n++
		}
	}
	x.UI.OK(fmt.Sprintf("%s: %d of %d changed", addr, n, len(hosts)))
	return nil
}

// needsCredentials is a registry asking for credentials this run does not
// have: CI fails the host; the maintainer's run leaves it to the inventory's
// workflow, which pushes with its own token.
func (self *deliveryRun) needsCredentials(h *deliveryHost, c *delivery.Registry, err error) {
	if self.ci {
		self.fail(h, fmt.Errorf("%w (%v)", noCredentials(c.Address.Registry), err))
		return
	}
	h.upload, h.viaWorkflow = false, true
	self.x.UI.Note(h.name + ": " + c.Address.Registry + " asks for credentials, and none are set here (FLEETMGR_REGISTRY_USERNAME and " +
		"FLEETMGR_REGISTRY_PASSWORD): the inventory's workflow pushes its bundle, with its own token.")
}

func behindReason(cur *delivery.OCIVersion, h *deliveryHost) string {
	return fmt.Sprintf("its registry holds version %d, under a manifest signed at %s, newer than this one's %s; hosts would refuse this one",
		cur.Seq, delivery.FormatTime(cur.ManifestTime), delivery.FormatTime(h.tag.Tagger))
}

// pushOCI pushes h's sealed bundle to its registry, as the next version of
// its tag.
func (self *deliveryRun) pushOCI(h *deliveryHost, body []byte) error {
	x := self.x
	c, err := self.registryOf(h.settings.URL)
	if err != nil {
		self.fail(h, err)
		return nil
	}
	x.UI.Command(fmt.Sprintf("PUT %s   # %d bytes, content id %s", c.Address.ManifestURL(h.settings.ID), len(body), h.contentID))
	if ok, err := x.Approve("Upload " + h.name + "'s bundle?"); !ok || err != nil {
		return err
	}
	p, err := c.Push(x.Context, h.settings.ID, body, h.contentID, h.tag.Tagger)
	switch {
	case err != nil && x.Context.Err() != nil:
		return err
	case errors.Is(err, delivery.ErrCredentialsNeeded):
		self.needsCredentials(h, c, err)
	case err != nil:
		self.fail(h, fmt.Errorf("pushing to %s: %w", c.Address.Registry, err))
	case p.Unchanged:
		h.outcome = "unchanged"
		x.UI.OK(h.name + ": the registry has this content already")
	case p.Behind != nil:
		self.skip(h, behindReason(p.Behind, h))
	default:
		h.outcome, h.seq, h.size = "delivered", int(p.Seq), int64(len(body))
		x.UI.OK(fmt.Sprintf("%s: version %d, %d bytes, manifest %s", h.name, p.Seq, len(body), p.Digest))
	}
	return nil
}

// deliverWorkflowStep starts the inventory's workflow for the hosts whose
// registry this run could not push to.
var deliverWorkflowStep = engine.Step{
	Title: "Start the inventory's deliver workflow",
	Why: "For hosts whose oci:// registry asked for credentials this run does not have, as GitHub's does: the inventory's workflow, " + deliverWorkflow +
		", runs fleetmgr host deliver --ci on main with its own GITHUB_TOKEN, and pushes their bundles under the manifests just pushed. " +
		"It is started through GitHub's API, on the inventory's origin, with the token in FLEETMGR_FORGE_TOKEN " +
		"(export FLEETMGR_FORGE_TOKEN=$(gh auth token)). With FLEETMGR_REGISTRY_USERNAME and FLEETMGR_REGISTRY_PASSWORD set, " +
		"host deliver pushes itself, and this is not needed.",
	When: func(x *engine.Ctx) (bool, string) {
		for _, h := range runOf(x).live() {
			if h.viaWorkflow {
				return true, ""
			}
		}
		return false, "no host waits for the workflow"
	},
	Do: engine.Func(func(x *engine.Ctx) error { return runOf(x).startWorkflow() }),
}

// startWorkflow starts deliver.yml on main through the API of the
// inventory's origin, GitHub's, once, for the hosts that wait for it. When
// it cannot, they are skipped, with the workflow's page to start it on.
func (self *deliveryRun) startWorkflow() error {
	x := self.x
	var hosts []*deliveryHost
	var names []string
	for _, h := range self.live() {
		if h.viaWorkflow {
			hosts = append(hosts, h)
			names = append(names, h.name)
		}
	}
	if len(hosts) == 0 {
		return nil
	}
	leave := func(why string) {
		for _, h := range hosts {
			self.skip(h, "its bundle is the inventory's workflow's to push, and it was not started: "+why)
		}
	}
	gh, err := githubRepoOf(x, self.flake)
	if err != nil {
		leave(err.Error() + "; set FLEETMGR_REGISTRY_USERNAME and FLEETMGR_REGISTRY_PASSWORD to push from here")
		return nil
	}
	page := (&url.URL{Scheme: "https", Host: forge.GitHub}).JoinPath(gh.Owner, gh.Name, "actions", "workflows", deliverWorkflow).String()
	f := forgeOf(x, gh)
	if err := f.Ready(x.Context); err != nil {
		leave(err.Error() + "; or start it on " + page)
		return nil
	}
	if err := f.DispatchWorkflow(x.Context, gh, deliverWorkflow, "main"); errors.Is(err, run.ErrNotRun) {
		return nil
	} else if err != nil {
		if errors.Is(err, engine.ErrStopped) || x.Context.Err() != nil {
			return err
		}
		leave(err.Error() + "; start it on " + page)
		return nil
	}
	x.UI.OK("started " + deliverWorkflow + " on " + gh.Slug())
	self.workflowRepo = gh.Slug()
	for _, h := range hosts {
		h.outcome = "workflow"
	}
	x.UI.OK("the workflow pushes the bundles of " + strings.Join(names, ", ") + " with its own token; see what became of each on " + page)
	return nil
}

// githubRepoOf is the GitHub repository, owner/name, of the checkout's
// origin: its address as git uses it, or as it is written when git rewrites
// it (url.<base>.insteadOf).
func githubRepoOf(x *engine.Ctx, dir string) (forge.Repo, error) {
	origin, err := fleetmgr.OriginOf(x, dir)
	if err != nil {
		return forge.Repo{}, err
	}
	written, _ := engine.Silently(x, nil, "git", "-C", dir, "config", "--get", "remote.origin.url")
	for _, addr := range []string{origin, written} {
		if r, err := forge.ParseRepo(addr); err == nil && r.OnGitHub() {
			return r, nil
		}
	}
	return forge.Repo{}, fmt.Errorf("the inventory's origin, %s, is not a repository on github.com, where the workflow runs", origin)
}

// noteRetries makes the client say each wait before another try, one line:
// "<registry> answered 503; trying again in 2s (2 of 4)".
func noteRetries(x *engine.Ctx, c *delivery.Registry) {
	c.OnRetry = func(r delivery.Retry) {
		var what string
		if _, err := strconv.Atoi(r.Cause); err == nil {
			what = "answered " + r.Cause
		} else {
			what = "failed (" + r.Cause + ")"
		}
		x.UI.Note(fmt.Sprintf("%s %s; trying again in %s (%d of %d)",
			c.Address.Registry, what, r.Wait.Round(100*time.Millisecond), r.Try+1, r.Of))
	}
}
