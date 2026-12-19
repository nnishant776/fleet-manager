package flows

import (
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/forge"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/forge/github"
)

// forgeOf is the forge repo is on, as the tools can ask it, or nil when
// they cannot ask it: then the flows show the steps on its web pages.
func forgeOf(x *engine.Ctx, repo forge.Repo) forge.Forge {
	if repo.OnGitHub() {
		return github.Forge{Runner: x.StepRunner(), LookPath: x.LookPath}
	}
	return nil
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
