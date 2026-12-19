// Package github is the forge.Forge of github.com, through the gh command:
// its login is the one gh keeps, and each call is the gh command a person
// would run.
package github

import (
	"context"
	"encoding/json"
	"os"
	"strconv"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/forge"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/run"
)

// Forge runs gh through Runner; LookPath finds gh.
type Forge struct {
	Runner   run.Runner
	LookPath func(string) (string, error)
}

var _ forge.Forge = Forge{}

// Ready says whether gh is installed and logged in.
func (self Forge) Ready(ctx context.Context) error {
	if _, err := self.LookPath("gh"); err != nil {
		return err
	}
	_, err := self.Runner.Run(ctx, run.Spec{Name: "gh", Args: []string{"auth", "status"}, Silent: true})
	return err
}

// DeployKeys lists them with gh api.
func (self Forge) DeployKeys(ctx context.Context, repo forge.Repo) ([]forge.DeployKey, error) {
	res, err := self.Runner.Run(ctx, run.Spec{Name: "gh", Args: []string{"api", "repos/" + repo.Slug() + "/keys"}, Quiet: true})
	if err != nil {
		return nil, err
	}
	var keys []forge.DeployKey
	return keys, json.Unmarshal([]byte(res.Stdout), &keys)
}

// AddDeployKey runs gh repo deploy-key add, which reads the key from a
// file: one made for it, and removed after.
func (self Forge) AddDeployKey(ctx context.Context, repo forge.Repo, title, key string) error {
	tmp, err := os.CreateTemp("", "fleet-deploy-*.pub")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, _ = tmp.WriteString(key + "\n")
	tmp.Close()
	_, err = self.Runner.Run(ctx, run.Spec{Name: "gh", Args: []string{"repo", "deploy-key", "add", tmp.Name(), "--repo", repo.Slug(), "--title", title},
		Changes: true})
	return err
}

// DeleteDeployKey runs gh repo deploy-key delete.
func (self Forge) DeleteDeployKey(ctx context.Context, repo forge.Repo, id int64) error {
	_, err := self.Runner.Run(ctx, run.Spec{Name: "gh", Args: []string{"repo", "deploy-key", "delete", strconv.FormatInt(id, 10), "--repo", repo.Slug()},
		Changes: true})
	return err
}

// DispatchWorkflow runs gh workflow run.
func (self Forge) DispatchWorkflow(ctx context.Context, repo forge.Repo, workflow, ref string) error {
	_, err := self.Runner.Run(ctx, run.Spec{Name: "gh", Args: []string{"workflow", "run", workflow, "--repo", repo.Slug(), "--ref", ref},
		Changes: true})
	return err
}

// OpenPullRequest runs gh pr create.
func (self Forge) OpenPullRequest(ctx context.Context, repo forge.Repo, base, head, title, body string) error {
	_, err := self.Runner.Run(ctx, run.Spec{Name: "gh", Args: []string{"pr", "create", "--repo", repo.Slug(), "--base", base, "--head", head,
		"--title", title, "--body", body}, Changes: true})
	return err
}
