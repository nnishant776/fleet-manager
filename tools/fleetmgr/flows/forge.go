package flows

import (
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/forge"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/inventory"
)

// forgeOf is the forge repo is on, as the tools can ask it, or nil when
// they cannot ask it: then the flows show the steps on its web pages. A
// repository on github.com is asked through GitHub's API. One on the host of
// the forge the inventory checkout declares (lib.mkFleet's forge), a Gitea or
// a Forgejo, is asked through its API, under /api/v1. Both take the token in
// FLEETMGR_FORGE_TOKEN.
func forgeOf(x *engine.Ctx, repo forge.Repo) forge.Forge {
	api := forge.API{Base: githubAPI, Token: os.Getenv(forge.TokenVariable), Client: forgeClient, Admit: x.Admit}
	if repo.OnGitHub() {
		return api
	}
	flake := x.Value("flake")
	if repo.Host == "" || flake == "" {
		return nil
	}
	out, err := engine.Silently(x, nil, "nix", inventory.LayoutArgs(flake)...)
	if err != nil {
		return nil
	}
	l, err := inventory.ParseLayout(out)
	if err != nil || l.Forge == nil || l.Forge.Kind != inventory.KindGitea || l.Forge.Host() != repo.Host {
		return nil
	}
	if api.Base, err = url.JoinPath(l.Forge.URL, "api", "v1"); err != nil {
		return nil
	}
	api.Gitea = true
	return api
}

// githubAPI is the address of GitHub's API.
var githubAPI = forge.GitHubAPI

// forgeClient is the HTTP client of a forge's API: one call that takes longer
// than this has failed.
var forgeClient = &http.Client{Timeout: time.Minute}

// askableForge is the repository at remote, and its forge when the tools
// can ask it from here; the forge is nil when they cannot, and when it is
// only the token that is missing, a note says so.
func askableForge(x *engine.Ctx, remote string) (forge.Repo, forge.Forge) {
	repo, err := forge.ParseRepo(remote)
	if err != nil {
		return forge.Repo{}, nil
	}
	f := forgeOf(x, repo)
	if f == nil {
		return repo, nil
	}
	if err := f.Ready(x.Context); err != nil {
		x.UI.Note(repo.Host + "'s API is not asked: " + err.Error())
		return repo, nil
	}
	return repo, f
}
