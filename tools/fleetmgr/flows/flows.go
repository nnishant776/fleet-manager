// Package flows holds fleetmgr's commands, one file each. A flow is a
// declaration: its inputs and its steps. To add one, write it in a new file
// and list it in Menu, or in All if it stays off the menu.
package flows

import "github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"

// Groups describes the intermediate commands: a short title for the menu,
// and what each is for.
var Groups = engine.Groups{
	"host":        {Title: "Work on a host", About: "Work on one host: check it, its secrets, its enrollment"},
	"secrets":     {Title: "Manage the secrets repository", About: "The secrets repository: hosts, users' passwords and keys"},
	"inventory":   {Title: "Manage the private inventory", About: "A private inventory: each host's own branch"},
	"support-key": {Title: "Manage the support account's key", About: "The key that opens the support account"},
	"signing-key": {Title: "Change the key you sign commits with", About: "The key that signs your commits, which hosts and pins check them against"},
	"trust":       {Title: "Manage the keys you trust", About: "The keys you trust, kept outside every checkout"},
	"repo":        {Title: "Manage the tools' own clones", About: "The tools' own clones of your repositories, by name"},
	"user":        {Title: "Manage your own keys and files", About: "Your own keys and files, for a user who has a branch of their own in the secrets repository"},
	"recovery":    {Title: "Move the recovery key", About: "Your recovery identity, which opens every secret: moving it to a new, post-quantum key"},
	"secret":      {Title: "Manage your own secrets", About: "Secrets of your own, which your hosts hand only to you"},
	"store":       {Title: "Manage the delivery store", About: "The store that hosts with conf.fleet.delivery take their configuration from"},
}

// Menu is what `fleetmgr` offers when run alone, the everyday work first: a
// host, then this machine, then the secrets repository one change at a time.
var Menu = []engine.Section{
	{Name: "Hosts", Flows: []*engine.Flow{HostCheck, HostSync, HostReboot, HostSet, HostSecret, HostEnroll, HostRekey, SupportKeyAdd, SupportKeyRemove, SupportKeyRotate, InventoryPin, InventoryImport, HostAdopt, HostNew, InventoryPublish, Deliver, StoreRevive}},
	{Name: "This machine", Flows: []*engine.Flow{Install, InstallPrep, Setup, TrustSigners, SigningKeyAdd, SigningKeyUse, SigningKeyRemove, RepoAdd, RepoList, RepoSync, Doctor, Unfinished, UnfinishedForget}},
	{Name: "Secrets", Flows: []*engine.Flow{
		SecretsUserPassword, SecretsUserKey, SecretsUserKeys, SecretsUserEnroll, SecretsUserRetire, SecretsUserRemove, SecretsHostEnroll, SecretsHostRekey, SecretsHostRetire, SecretsRecoveryRotate, SecretsRecoveryFinish,
	}},
	{Name: "Your own account", Flows: []*engine.Flow{UserInit, UserPassword, UserKeys, UserSecretSet, UserSecretUnset}},
}

// Every command that takes a checkout or a repository starts by bringing the
// tool's clone up to date when it was given a name (cloneSync, repo.go), and
// every command that reads a checkout then compares its keys with the ones
// you trust (signersCheck, trust.go); fleetmgr trust signers is that comparison
// itself.
func init() {
	for _, f := range All() {
		if f != TrustSigners && hasInput(f, "flake") {
			f.Steps = append([]engine.Step{signersCheck}, f.Steps...)
		}
		if hasInput(f, "flake") || hasInput(f, "repo") {
			f.Steps = append([]engine.Step{cloneSync}, f.Steps...)
		}
	}
}

func hasInput(f *engine.Flow, name string) bool {
	for _, in := range f.Inputs {
		if in.Name == name {
			return true
		}
	}
	return false
}

// All is every flow: the menu's, in its order, then those only typed.
func All() []*engine.Flow {
	var all []*engine.Flow
	for _, s := range Menu {
		all = append(all, s.Flows...)
	}
	return append(all, Docs)
}
