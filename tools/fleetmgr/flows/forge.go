package flows

import (
	"net/http"
	"os"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/forge"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/forge/gitea"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/forge/github"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/inventory"
)

// forgeOf is the forge repo is on, as the tools can ask it, or nil when
// they cannot ask it: then the flows show the steps on its web pages. A
// repository on github.com is GitHub's, asked with gh. One on the host of the
// forge the inventory checkout declares (lib.mkFleet's forge), a Gitea or a
// Forgejo, is asked through its API with the token in FLEETMGR_FORGE_TOKEN.
func forgeOf(x *engine.Ctx, repo forge.Repo) forge.Forge {
	if repo.OnGitHub() {
		return github.Forge{Runner: x.StepRunner(), LookPath: x.LookPath}
	}
	if repo.Host == "" {
		return nil // not a repository on a forge
	}
	if d := declaredForge(x); d != nil && d.Kind == inventory.KindGitea && d.Host() == repo.Host {
		return gitea.Forge{URL: d.URL, Token: os.Getenv(gitea.TokenVariable), Client: forgeClient, Admit: x.Admit}
	}
	return nil
}

// forgeClient is the HTTP client of a forge's API: one call that takes longer
// than this has failed.
var forgeClient = &http.Client{Timeout: time.Minute}

// declaredForge is the forge the inventory checkout, the run's flake,
// declares, or nil when the run has no checkout or it declares none.
func declaredForge(x *engine.Ctx) *inventory.Forge {
	flake := x.Value("flake")
	if flake == "" {
		return nil
	}
	out, err := engine.Silently(x, nil, "nix", inventory.LayoutArgs(flake)...)
	if err != nil {
		return nil
	}
	l, err := inventory.ParseLayout(out)
	if err != nil {
		return nil
	}
	return l.Forge
}

// askableForge is the repository at remote, and its forge when the tools
// can ask it from here; the forge is nil when they cannot.
func askableForge(x *engine.Ctx, remote string) (forge.Repo, forge.Forge) {
	repo, err := forge.ParseRepo(remote)
	if err != nil {
		return forge.Repo{}, nil
	}
	f := forgeOf(x, repo)
	if f == nil || f.Ready(x.Context) != nil {
		return repo, nil
	}
	return repo, f
}
