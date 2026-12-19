<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr host deliver

Sign each delivery host's manifest, and push its bundle, encrypted to its bundle key, to its registry, or send it over SSH.

For hosts whose conf.fleet.delivery.url is set, which fetch from an oci:// registry instead of
the forge. For each, fleetmgr fetches its branch of the inventory, its branch of the
secrets and its users' branches, checks the manifest, the tag delivery/\<host>, and signs
and pushes a new one when a tip moved or it runs out within half its window. It reads
each host's tag at the registry, and for those that changed builds a bundle with exactly
the four kinds of ref, pads it, encrypts it to the host's bundle key alone, and pushes it
as a version of the tag named after the host's id. One line per host says what became of
it: delivered \<seq> \<size>, unchanged, left to the inventory's workflow, started on
\<owner>/\<name>, or skipped: \<reason>. It exits 0 when every host was delivered,
unchanged or left to the workflow, 2 when any was skipped, and 1 on an error.

--renew signs every manifest anew, reading every tip; run it weekly. --ci is the
inventory's CI job: it never signs a manifest, skips a host whose manifest does not name
the tips (the maintainer's next host deliver does), and asks nothing.

In CI, fleetmgr pushes to ghcr.io with the job's GITHUB_ACTOR and GITHUB_TOKEN, and to any
other registry with FLEETMGR_REGISTRY_USERNAME and FLEETMGR_REGISTRY_PASSWORD. Your host deliver signs
and pushes the manifests as always, then pushes the bundles itself, with FLEETMGR_REGISTRY_*
when set; when the registry asks for credentials it does not have, it starts the
inventory's workflow, deliver.yml, through the forge's API with the token in
FLEETMGR_FORGE_TOKEN, and the workflow pushes them with its job's own credentials, and
says so: you need no registry credentials. fleetmgr starts the workflow for an inventory
whose origin is on github.com (export FLEETMGR_FORGE_TOKEN=$(gh auth token)); for an
inventory elsewhere it skips such hosts, and you set FLEETMGR_REGISTRY_USERNAME and
FLEETMGR_REGISTRY_PASSWORD to push from your run.

A host whose definition no longer sets conf.fleet.delivery.url, but which has a manifest, is
moving back to the forge: the commit that unsets it reaches it only in a delivery. Your host deliver
(--all, or the host named) makes it a last one, with the registry and the id of its manifest, which it
still has, and says so. Its manifest stays while that delivery is inside its window, signed anew
only when a tip moves, never for time alone; a run that finds it past its window with nothing new
deletes delivery/\<host> on origin, but only once its registry holds the last delivery; if it
never got there, a new manifest is signed. Later runs skip the host.
CI pushes the last delivery under that manifest, as for any host, and never signs or deletes one.
A leaving host whose enrollment record names no deploy keys gets no last delivery, as it would have
nothing to fetch from the forge with: fleetmgr host enroll \<host> --forge makes and registers them first, then sends it.

A host whose registry changed (its own conf.fleet.delivery.url, or the fleet's deliveryUrl it takes), with the same id,
is moving: it fetches from the registry its manifest names until it runs the configuration that names the new
one, and refuses a manifest that names another. So its deliveries keep going to the registry its manifest names,
with the tips of now, which carry the change, and the run says so; CI pushes them there too. --moved, with the
hosts named, says they have switched: their manifests are signed for the new registry, and their files go there.
fleetmgr host enroll \<host> gives it once it has seen the switch, and checks the host takes its delivery there.

--protocol says how the files go. oci, the default, is all of the above. ssh is the escape hatch
when the registry fails: no registry is asked, and for each host the file is built as for the
registry, copied as support into the host's inbox (/var/lib/fleet-sync/delivery/inbox), and
the host's sync started, which reads it with no network and checks it as it checks a download.
The run then checks that the host took that file. file writes each host's file, \<id>.age, to
--out, for an install from a file, carried on a stick: add --delivery-file \<path> to install
prep's line. With ssh and file, a fetch that fails uses what the clones have, and a manifest
that cannot be pushed to origin is delivered anyway and kept as pending: the next host deliver,
of any protocol, pushes it first.
--ci goes only with oci.

```
fleetmgr host deliver [HOST]... [flags]

fleetmgr host deliver desk1 --flake inventory --repo secrets
fleetmgr host deliver --all --renew --flake inventory
fleetmgr host deliver --all --ci
fleetmgr host deliver desk1 --protocol ssh
fleetmgr host deliver laptop3 --protocol file --out /media/stick
```

## Flags

| Flag | |
|---|---|
| `--flake` | A checkout or a flake reference, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to this directory's flake, then /etc/nixos |
| `--host` | A host to deliver; may be given more than once |
| `--all` | Every host whose conf.fleet.delivery.url is set |
| `--renew` | Sign each manifest anew, with every tip read now, though nothing moved; run it weekly |
| `--ci` | Push with the job's own credentials (GITHUB_ACTOR and GITHUB_TOKEN for ghcr.io, FLEETMGR_REGISTRY_USERNAME and FLEETMGR_REGISTRY_PASSWORD for another registry), never sign a manifest, skip a host whose manifest is behind, and ask nothing |
| `--protocol` | oci: push to the hosts' registries; ssh: copy each into its host's inbox as support, and sync it; file: write each to --out |
| `--out` | With --protocol file, and only with it: the directory each host's file, \<id>.age, is written to |
| `--moved` | For a host whose registry changed: it runs the configuration with the new one, so its manifest is signed for it and its file goes there. fleetmgr host enroll gives it once it has seen the host switch; without it such a host gets its deliveries from its old registry, which carry the change. Only with hosts named, not --all or --ci |
| `--repo` | For hosts that deliver through a registry: your clone of the secrets repository, or its name (fleetmgr repo list); by default the tool's own clone of the hosts' conf.secrets.repo.url, then FLEETMGR_SECRETS_REPO |

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.
A value that is neither given nor has a default is asked for on a terminal.

## Steps

1. **Bring the tool's clone up to date.** You named a repository, so the command works in the tool's own clone of it. It is fetched, and main's newest commit is taken only if it is signed by a key you trust and follows the commit you trusted last; the clone then stands there.

2. **Compare the checkout's keys with the ones you trust.** Commits are checked against your own copy of each repository's keys, not against the checkout's fleet/allowed_signers. A difference means the keys changed since you trusted them: expected if you changed them, worth a look if not.

3. **Read which hosts deliver through a registry.** From each host's conf.fleet.delivery: its registry, its id and its manifest's window. A host named that has no registry is skipped.

4. **Check the inventory checkout.** The hosts' settings are read from it, so it must hold no uncommitted change, and its newest commit must be signed by a key you trust. Manifests and commits are checked against your own copy of its keys; CI, which has none, takes the file of the main it checked out.

5. **Fetch the hosts' branches and their manifests.** From both repositories, every object checked: each host's branch of the inventory and of the secrets, its users' branches, and the tags delivery/\<host>. The host's bundle key comes from its enrollment record, as bundle_recipient; a host whose record has none is skipped. The record's age_recipient must be one its secrets file is encrypted to.

6. **Check or sign each host's manifest.** A manifest names the host's two branches and its users' branches as floors, and runs out after its window. You sign a new one when a tip moved, --renew asks, or it runs out within half its window; CI never signs, and skips a host whose manifest is behind.

7. **Read each host's tag at its registry.** The tag's manifest names the content id of the version there; the content id names the commits and the bundle key its bundle would be encrypted to. Only the hosts whose version holds something else are built and pushed. A version under a newer manifest than this one is left alone, and the host skipped.

8. **Build, encrypt and upload the changed hosts' bundles.** In a fresh bare repository: exactly the host's refs, with their full history, bundled and checked, then padded and encrypted with age to the host's bundle key alone. Each push gives the version three annotations: the content id, the manifest's signing time and the next sequence number. A host whose registry asks for credentials this run does not have is left to the inventory's workflow.

9. **Build and encrypt each host's file, and write it.** As for the registry: exactly the host's refs, with their full history, bundled and checked, then padded and encrypted with age to the host's bundle key alone. Each is written to --out as \<id>.age, the host's id, which names no host.

10. **Build and encrypt each host's file, and send it to the host over SSH.** As for the registry, built and encrypted to the host's bundle key alone. As support, with no agent forwarded: the file goes into the host's inbox, /var/lib/fleet-sync/delivery/inbox, which only root can write to, and the host's sync is started. It reads the file with no network, checks it as it checks a download, and removes it. The run then reads the host's freshness record, to see that it took this file, and what it runs.

11. **Start the inventory's deliver workflow.** For hosts whose oci:// registry asked for credentials this run does not have: the inventory's workflow, deliver.yml, runs fleetmgr host deliver --ci on main with the job's own credentials, and pushes their bundles under the manifests just pushed. It is started through the forge's API, with the token in FLEETMGR_FORGE_TOKEN (on GitHub, export FLEETMGR_FORGE_TOKEN=$(gh auth token)), for an inventory whose origin is on github.com; for an inventory elsewhere, these hosts are skipped. With FLEETMGR_REGISTRY_USERNAME and FLEETMGR_REGISTRY_PASSWORD set, host deliver pushes itself, and this is not needed.

12. **Report.** One line per host: delivered \<seq> \<size>, unchanged, left to the inventory's workflow, started on \<owner>/\<name>, delivered over SSH \<size>, written \<path> \<size>, or skipped: \<reason>.

It needs `git`, `nix`, `age`, `ssh-keygen` on the PATH; `fleetmgr doctor` says where to get them.
