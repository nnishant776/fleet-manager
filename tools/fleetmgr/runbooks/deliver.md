<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr deliver

Sign each delivery host's manifest, and upload its bundle, encrypted to its bundle key, to its store.

For hosts whose conf.fleet.delivery.url is set, which fetch from a store instead of
the forge. For each, fleetmgr fetches its branch of the inventory, its branch of the
secrets and its users' branches, checks the manifest, the tag delivery/\<host>, and signs
and pushes a new one when a tip moved or it runs out within half its window. It asks
each store which hosts changed, and for those builds a bundle with exactly the four
kinds of ref, encrypts it to the host's bundle key alone, and uploads it, each
request signed with your signing key. One line per host says what became of it:
delivered \<seq> \<size>, unchanged, left to the inventory's workflow, started on
\<owner>/\<name>, or skipped: \<reason>. It exits 0 when every host was delivered,
unchanged or left to the workflow, 2 when any was skipped, and 1 on an error.

--renew signs every manifest anew, reading every tip; run it weekly. --ci is the
inventory's CI job: it authenticates with GitHub Actions' OIDC token, never signs a
manifest, skips a host whose manifest does not name the tips (the maintainer's next
deliver does), and asks nothing.

A host whose conf.fleet.delivery.url is an oci://\<registry>/\<repository> gets its bundle
there instead, as a version of the tag named after its id, padded like every bundle. CI
pushes it with GITHUB_ACTOR and GITHUB_TOKEN to ghcr.io (no OIDC), or with
FLEETMGR_REGISTRY_USERNAME and FLEETMGR_REGISTRY_PASSWORD elsewhere. Your deliver signs
and pushes the manifests as always, then pushes the bundles itself, with FLEETMGR_REGISTRY_*
when set; when the registry asks for credentials it does not have, as GitHub's does, it
starts the inventory's workflow (gh workflow run deliver.yml), which pushes them with its own
token, and says so: you need no registry token.

A host whose definition no longer sets conf.fleet.delivery.url, but which has a manifest, is
moving back to the forge: the commit that unsets it reaches it only in a delivery. Your deliver
(--all, or the host named) makes it a last one, with the store and the id of its manifest, which it
still has, and says so. Its manifest stays while that delivery is inside its window, signed anew
only when a tip moves, never for time alone; a run that finds it past its window with nothing new
deletes delivery/\<host> on origin; at an oci:// registry, only once the registry holds the
last delivery, and a new manifest is signed if it never got there. Later runs skip the host.
CI pushes the last delivery under that manifest, as for any host, and never signs or deletes one.

```
fleetmgr deliver [HOST]... [flags]

fleetmgr deliver desk1 --flake inventory --repo secrets
fleetmgr deliver --all --renew --flake inventory
fleetmgr deliver --all --ci
```

## Flags

| Flag | |
|---|---|
| `--flake` | A checkout or a flake reference, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to this directory's flake, then /etc/nixos |
| `--host` | A host to deliver; may be given more than once |
| `--all` | Every host whose conf.fleet.delivery.url is set |
| `--renew` | Sign each manifest anew, with every tip read now, though nothing moved; run it weekly |
| `--ci` | Authenticate with GitHub Actions' OIDC token (GITHUB_TOKEN for an oci:// registry on ghcr.io), never sign a manifest, skip a host whose manifest is behind, and ask nothing |
| `--repo` | For hosts that deliver through a store: your clone of the secrets repository, or its name (fleetmgr repo list); by default the tool's own clone of the hosts' conf.secrets.repo.url, then FLEETMGR_SECRETS_REPO |

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.
A value that is neither given nor has a default is asked for on a terminal.

## Steps

1. **Bring the tool's clone up to date.** You named a repository, so the command works in the tool's own clone of it. It is fetched, and main's newest commit is taken only if it is signed by a key you trust and follows the commit you trusted last; the clone then stands there.

2. **Compare the checkout's keys with the ones you trust.** Commits are checked against your own copy of each repository's keys, not against the checkout's fleet/allowed_signers. A difference means the keys changed since you trusted them: expected if you changed them, worth a look if not.

3. **Read which hosts deliver through a store.** From each host's conf.fleet.delivery: its store, its id and its manifest's window. A host named that has no store is skipped.

4. **Check the inventory checkout.** The hosts' settings are read from it, so it must hold no uncommitted change, and its newest commit must be signed by a key you trust. Manifests and commits are checked against your own copy of its keys; CI, which has none, takes the file of the main it checked out.

5. **Fetch the hosts' branches and their manifests.** From both repositories, every object checked: each host's branch of the inventory and of the secrets, its users' branches, and the tags delivery/\<host>. The host's bundle key comes from its enrollment record, as bundle_recipient; a host whose record has none is skipped. The record's age_recipient must be one its secrets file is encrypted to.

6. **Check or sign each host's manifest.** A manifest names the host's two branches and its users' branches as floors, and runs out after its window. You sign a new one when a tip moved, --renew asks, or it runs out within half its window; CI never signs, and skips a host whose manifest is behind.

7. **Ask each store which hosts changed.** One request per store, with each host's content id, which names the commits and the bundle key its bundle would be encrypted to; for an oci:// registry, one read of each host's tag, whose manifest names its content id. Only the hosts whose newest version holds something else are built and uploaded. A registry's version under a newer manifest than this one is left alone, and the host skipped.

8. **Build, encrypt and upload the changed hosts' bundles.** In a fresh bare repository: exactly the host's refs, with their full history, bundled and checked, then padded and encrypted with age to the host's bundle key alone. Each upload names the bundle's hash and content id, and the manifest's signing time; to a registry, as the version's annotations, with the next sequence number. A host whose registry asks for credentials this run does not have is left to the inventory's workflow.

9. **Start the inventory's deliver workflow.** For hosts whose oci:// registry asked for credentials this run does not have, as GitHub's does: the inventory's workflow, deliver.yml, runs deliver --ci on main with its own GITHUB_TOKEN, and pushes their bundles under the manifests just pushed. It is started with your gh login on the inventory's origin. With FLEETMGR_REGISTRY_USERNAME and FLEETMGR_REGISTRY_PASSWORD set, deliver pushes itself, and this is not needed.

10. **Report.** One line per host: delivered \<seq> \<size>, unchanged, left to the inventory's workflow, started on \<owner>/\<name>, or skipped: \<reason>.

It needs `git`, `nix`, `age`, `ssh-keygen` on the PATH; `fleetmgr doctor` says where to get them.
