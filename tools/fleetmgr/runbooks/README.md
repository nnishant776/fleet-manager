<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr runbooks

One page per command: what it is for, its flags, and its steps with the
commands they run. `fleetmgr` shows the same as it goes, and with `--dry-run` it
shows every step and command for a real host and changes nothing. `fleetmgr` with
no arguments offers these as a menu.

| Command | What it does |
|---|---|
| [`fleetmgr host check`](host-check.md) | Check a host: configuration, sync, secrets and health, without changing anything |
| [`fleetmgr host sync`](host-sync.md) | Have a host fetch its configuration and secrets now, rather than at its next timer, and check what it then runs |
| [`fleetmgr host reboot`](host-reboot.md) | Restart a host's machine over SSH, wait for it, and check it boots, lets support in and opens its secrets |
| [`fleetmgr host set`](host-set.md) | Set, unset, or add to or remove from a list, one conf.* option of a host: written where its folder defines it, checked, committed, pushed and published |
| [`fleetmgr host secret`](host-secret.md) | Add or change a host secret: encrypt, commit, push, and declare it in the host's configuration |
| [`fleetmgr host enroll`](host-enroll.md) | Enroll a running host: identity, enrollment, keys, first sync |
| [`fleetmgr host rekey`](host-rekey.md) | Give an enrolled host a new, post-quantum age key over SSH, never leaving it a file it cannot open |
| [`fleetmgr support-key add`](support-key-add.md) | Let one more key open a host's support account, testing it before you rely on it |
| [`fleetmgr support-key remove`](support-key-remove.md) | Stop a key opening a host's support account, once another key is proven |
| [`fleetmgr support-key rotate`](support-key-rotate.md) | Replace the key that opens a host's support account, testing each step |
| [`fleetmgr inventory pin`](inventory-pin.md) | Pin fleet-manager's newest trusted commit, or a given one, in the inventory, check every host, commit and push |
| [`fleetmgr inventory import`](inventory-import.md) | Copy a host's definition from fleet-manager into the inventory, adjusted, check it, commit, push and publish its branch |
| [`fleetmgr host adopt`](host-adopt.md) | Take in a running NixOS machine the inventory does not have |
| [`fleetmgr host adopt-owner`](host-adopt-owner.md) | Take in the owner a personal machine of the inventory made at its first boot |
| [`fleetmgr host new`](host-new.md) | Write a new host's folder, publish it, print the install line, and set up its secrets from the enrollment file the installer makes |
| [`fleetmgr inventory publish`](inventory-publish.md) | Cut each host's own files from main into its branch, host/\<name>, signed, and push them |
| [`fleetmgr host deliver`](host-deliver.md) | Sign each delivery host's manifest, and push its bundle, encrypted to its bundle key, to its registry, or send it over SSH |
| [`fleetmgr registry prune`](registry-prune.md) | Delete the versions at the delivery hosts' registries that no host takes |
| [`fleetmgr install`](install.md) | Install a host from the configuration onto this machine's disks, from the installer |
| [`fleetmgr install prep`](install-prep.md) | Check the commits a host's install takes, and print the line to run on the installer |
| [`fleetmgr setup`](setup.md) | Set up this machine as the maintainer's: recovery identity, signing key, both checkouts |
| [`fleetmgr trust signers`](trust-signers.md) | Keep your own copy of a checkout's fleet/allowed_signers, which its commits are checked against |
| [`fleetmgr signing-key add`](signing-key-add.md) | Make a key that signs commits, and have the inventory and fleet-manager trust it beside your current one |
| [`fleetmgr signing-key use`](signing-key-use.md) | Sign with a key once both lists and every host trust it: your clones and checkouts are switched to it |
| [`fleetmgr signing-key remove`](signing-key-remove.md) | Take a key out of the inventory's and fleet-manager's lists, once nothing you sign with uses it |
| [`fleetmgr repo add`](repo-add.md) | Clone a repository for the tools to work in, check its keys and main, and give it a name |
| [`fleetmgr repo list`](repo-list.md) | List the names of the tools' clones, and the commits you trust in each |
| [`fleetmgr repo sync`](repo-sync.md) | Fetch the tools' clones, show the new commits and who signed them, and accept them |
| [`fleetmgr doctor`](doctor.md) | Check this machine has the tools fleetmgr uses |
| [`fleetmgr unfinished`](unfinished.md) | List the unfinished runs whose answers are kept, and the line that goes on with each |
| [`fleetmgr unfinished forget`](unfinished-forget.md) | Drop the answers an unfinished run kept, or every one's, without running anything |
| [`fleetmgr secrets user-password`](secrets-user-password.md) | Set the user's password on that host |
| [`fleetmgr secrets user-key`](secrets-user-key.md) | Generate the user's SSH key on that host |
| [`fleetmgr secrets user-keys`](secrets-user-keys.md) | Set the SSH keys that may log in as the user, or unlock their sudo, on that host |
| [`fleetmgr secrets user-enroll`](secrets-user-enroll.md) | List a user on hosts and move their files to a branch of their own |
| [`fleetmgr secrets user-retire`](secrets-user-retire.md) | Take a user off the hosts that list them and delete their branch |
| [`fleetmgr secrets user-remove`](secrets-user-remove.md) | Delete users/\<user>/\<host>.yaml once the host no longer needs it |
| [`fleetmgr secrets host-enroll`](secrets-host-enroll.md) | Only the secrets repository's half of fleetmgr host enroll: admit a host from an enrollment file you already have |
| [`fleetmgr secrets host-rekey`](secrets-host-rekey.md) | Only the secrets repository's half of fleetmgr host rekey: point a reinstalled host at the new key in its enrollment file |
| [`fleetmgr secrets host-retire`](secrets-host-retire.md) | Remove a host and its files |
| [`fleetmgr secrets recovery rotate`](secrets-recovery-rotate.md) | Make a new post-quantum recovery identity, and add it to every file beside the old one |
| [`fleetmgr secrets recovery finish`](secrets-recovery-finish.md) | Remove the previous recovery key from every file, once the new one opens them all |
| [`fleetmgr user init`](user-init.md) | Make your age identity, your signing key and the enrollment file to give the maintainer |
| [`fleetmgr user password`](user-password.md) | Set your password on hosts, on your own branch |
| [`fleetmgr user keys`](user-keys.md) | Set the SSH keys that may log in as you, or unlock your sudo, on hosts, on your own branch |
| [`fleetmgr user secret set`](user-secret-set.md) | Store a secret of your own, which your hosts hand only to you, on your own branch |
| [`fleetmgr user secret unset`](user-secret-unset.md) | Remove a secret of your own from your files, on your own branch |
| [`fleetmgr docs`](docs.md) | Write the runbook pages, tools/fleetmgr/runbooks, from the flows themselves, and the parts of the guide that follow from its order and headings |
