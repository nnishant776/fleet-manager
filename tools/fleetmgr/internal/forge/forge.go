package forge

import (
	"context"
	"time"
)

// DeployKey is a key a repository lets fetch it.
type DeployKey struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Key      string `json:"key"` // the key's type and body, without a comment
	ReadOnly bool   `json:"read_only"`
}

// Forge is what the tools ask of the forge a repository is on. A call that
// changes something there goes through the runner's gate, as any change
// does: in a dry run it comes back as run.ErrNotRun.
type Forge interface {
	// Ready says why the forge cannot be asked from here, or nil when it
	// can. When it cannot, the flows show the steps on the forge's web pages.
	Ready(ctx context.Context) error
	// DeployKeys are the repository's deploy keys.
	DeployKeys(ctx context.Context, repo Repo) ([]DeployKey, error)
	// AddDeployKey adds key, a public key line, as a read-only deploy key
	// titled title.
	AddDeployKey(ctx context.Context, repo Repo, title, key string) error
	// DeleteDeployKey deletes the deploy key with the id.
	DeleteDeployKey(ctx context.Context, repo Repo, id int64) error
	// DispatchWorkflow starts the workflow, a file in the repository's
	// workflows folder, on ref.
	DispatchWorkflow(ctx context.Context, repo Repo, workflow, ref string) error
	// OpenPullRequest opens a pull request from head to base.
	OpenPullRequest(ctx context.Context, repo Repo, base, head, title, body string) error
}

// PackageVersion is one version of a container package at a forge's
// registry.
type PackageVersion struct {
	// ID is what the forge names the version by when it deletes it.
	ID string
	// Tags are the tags on it; none when it is untagged.
	Tags []string
	// Created is when it was pushed.
	Created time.Time
}

// Packages is what the tools ask of the container registry a forge runs. A
// delete goes through the runner's gate, as any change does.
type Packages interface {
	// Ready says why the forge cannot be asked from here, or nil when it
	// can.
	Ready(ctx context.Context) error
	// PackageVersions are the versions of owner's container package name.
	PackageVersions(ctx context.Context, owner, name string) ([]PackageVersion, error)
	// DeletePackageVersion deletes one of them.
	DeletePackageVersion(ctx context.Context, owner, name string, v PackageVersion) error
}
