<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr host enroll

Enroll a running host: identity, enrollment, keys, first sync.

For a host that already runs, and whose configuration in this repository sets
conf.secrets.repo.url. fleetmgr records the host's key, once you have compared its
fingerprint with the host's console, and logs in as its admin account with the key --key names: a
key file, through an agent that holds it alone and is forwarded, or the .pub of a key your agent
holds, such as one on a security key, with nothing forwarded. The admin's sudo may take a
forwarded key, a rule, or its password, which is asked for once and held in memory. fleetmgr
switches the host to that configuration if it
does not run it yet or runs another repository's, creates its identity, copies its
enrollment file here and checks it, enrolls it in the secrets repository and pushes,
registers its deploy keys read-only if it fetches from the forge, then syncs the host and
checks it. Steps that are
done already are skipped, so it can be run again after a failure.

On a host that is enrolled already, it completes the identity: init makes a key the host lacks,
such as its bundle key, and when the enrollment file names a bundle key the record on host/\<host>
lacks, or another one, the record is updated in a commit of its own and pushed. An enrollment
file that names no bundle key stops the run, which then enrolls nothing. A host that takes
deliveries is then delivered again, to the bundle key its record names.

The switch is a trial. The host fetches its secrets first, so that the new system has
support's keys. The new system is activated with a timer armed that brings back the one
before after --trial-minutes, and it stays, as the boot default, only once fleetmgr has
logged in to it as support. A configuration that cuts the host off so undoes itself.

The host is to take its configuration and secrets from a registry instead of the forge: the one --delivery
\<registry url> names, or else the fleet's, deliveryUrl in the inventory's lib.mkFleet. A host whose definition
gives it a registry already keeps it. Otherwise delivery.nix, beside its definition in the inventory, sets
conf.fleet.delivery, with a new random id, and the registry only when it is not the fleet's; it is committed,
pushed and published. With neither registry the run stops before it changes anything. Once the host is enrolled,
fleetmgr host deliver signs its manifest and pushes its file (when your run has no credentials for the registry,
the inventory's workflow pushes the first one a few minutes later), before the switch or the sync that moves it to
the registry. Such a host needs no deploy keys: its init makes none. On a host that runs already, this is how it
moves to a registry.

A host that has a registry moves to another one with --delivery \<its url>: the url is changed where its files set
it, or added beside its id, committed, pushed and published; it keeps its id. A change of deliveryUrl moves every
host that takes it, and host enroll \<host>, with no flag, finishes each one's move. A host fetches only from the
registry its running configuration names, so its deliveries go to its old registry, carrying the change, until it
has switched: the run waits for its file there, syncs the host until it has taken it, runs fleetmgr host deliver
--moved, which signs its manifest for the new registry and sends its file there, and checks that the host takes
its deliveries from there.

A host that takes deliveries and still has deploy keys, from the time it fetched from the forge, loses them at the end,
once it is proven to take its deliveries: /etc/nixos fetches from its delivery mirror, it took the delivery its manifest
names (and the registry's newest file), its syncs took that delivery's commits, and its sync has no notice. Where
the inventory's workflow pushes the file, this waits up to 20 minutes for it, then syncs the host once. Then, once
you confirm, the keys are deleted on the forge (through its API, or on the web page) and on the host,
its record is updated and pushed, and the host is delivered again. Until the proof holds, the keys stay, and the run
stops: run it again later.

With --forge, the last resort, the host fetches from the forge, with deploy keys, and one that takes deliveries moves
back there. Its init makes its deploy keys again,
its record is updated, "its deploy keys added", and pushed, and both keys are registered read-only. Then conf.fleet.delivery
is taken out of its folder in the inventory (delivery.nix goes when it sets nothing else), committed, pushed and published;
fleetmgr host deliver sends the host one last delivery, which holds that change; and once the registry has it, the host is
synced until /etc/nixos fetches from the forge, and checked. --forge and --delivery cannot be given together.

```
fleetmgr host enroll [HOST] [flags]

fleetmgr host enroll pi1 --key ~/.ssh/admin_key --repo ~/Projects/secrets
```

## Flags

| Flag | |
|---|---|
| `--flake` | A checkout or a flake reference, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to this directory's flake, then /etc/nixos |
| `--host` | A host of the configuration (hosts/\<name>) |
| `--address` | A name or IP address for SSH; defaults to the host's name |
| `--admin` | The account with sudo to log in as until the host has support; admin by default |
| `--user` | The account for the steps after the switch; support by default, which needs nothing forwarded |
| `--key` | A private key file, which an agent fleetmgr starts holds alone and forwards; or the .pub of a key your agent holds, such as one on a security key, which logs in with nothing forwarded |
| `--host-key` | SHA256:…, as ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub prints it on the host's console; only needed when this machine does not know the host's key yet and cannot ask |
| `--admin-password-stdin` | read the admin-password from standard input, instead of being asked. Only needed when the admin account's sudo asks for its password; asked for then, or read from --admin-password-stdin. It is kept in memory only, and passed to sudo on the host on stdin |
| `--trial-minutes` | After the switch, fleetmgr must log in to the new system as support within this time, or the host goes back to the system it ran before; 5 by default. A fraction is fine: 0.5 is thirty seconds |
| `--repo` | Your clone of the secrets repository, left on main, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to FLEETMGR_SECRETS_REPO, then this directory |
| `--recovery` | Your passphrase-encrypted age identity (age -p). Empty: sops uses SOPS_AGE_KEY_FILE or SOPS_AGE_KEY |
| `--delivery` | The oci://\<registry>/\<repository> of a registry: the host takes its configuration and secrets from it, as one file encrypted to it, instead of from the forge (conf.fleet.delivery.url), and needs no deploy keys: it makes none, and host enroll and host adopt remove any it has at the end, once it has taken a delivery. By default the fleet's registry, deliveryUrl in the inventory's lib.mkFleet, which the host's files leave to the fleet: they set only its id. Without either, the run stops before it changes anything; --forge puts the host on the forge instead |
| `--delivery-id` | The host's id at its registry, 32 hexadecimal digits; by default a new random one |
| `--forge` | The last resort: the host fetches its configuration and secrets from the forge, with deploy keys made and registered for it, instead of from a registry. With host enroll, a host that takes deliveries moves back: its conf.fleet.delivery is taken out of the inventory, and one last delivery moves it |
| `--switch-to` | A flake reference; defaults to the newest commit of github:nnishant776/fleet-manager's main, once it is signed by a key in the checkout's fleet/allowed_signers |
| `--register-with` | Run with the public key on stdin, instead of the forge's API or the web page; for scripts |
| `--deregister-with` | Run with each public key on stdin, instead of the forge's API or the web page, when a host that takes deliveries loses its deploy keys; for scripts |
| `--sync` | Sync the host at the end and run fleetmgr host check (default true) |

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.
A value that is neither given nor has a default is asked for on a terminal.

## Steps

1. **Bring the tool's clone up to date.** You named a repository, so the command works in the tool's own clone of it. It is fetched, and main's newest commit is taken only if it is signed by a key you trust and follows the commit you trusted last; the clone then stands there.

2. **Compare the checkout's keys with the ones you trust.** Commits are checked against your own copy of each repository's keys, not against the checkout's fleet/allowed_signers. A difference means the keys changed since you trusted them: expected if you changed them, worth a look if not.

3. **Write HOST's registry into the inventory.** HOST is to take its configuration and secrets from a registry: the one --delivery names, or else the fleet's, deliveryUrl in the inventory's lib.mkFleet. delivery.nix, beside its definition, sets its id there, and the registry too when it is not the fleet's; it is shown first, and committed once it evaluates. A host that has a registry already keeps it, and nothing is written, unless --delivery names another one: then the url is changed where its files set it, or added beside its id, and the host keeps its id (a move, which the steps after the switch finish). With neither registry the run stops here, before anything changes. The inventory must be clean, level with origin's main, and that commit signed by a key you trust.

4. **Push it.** Puts the commit on origin's main, once it checks that a key you trust signed it, as hosts check. A push that is not a fast-forward is refused: then someone else pushed first.

5. **Publish its branch.** HOST fetches its own branch, host/HOST, not main: it takes the change from there, and its first file at the registry is cut from it.

6. **Know HOST's host key.** Every login checks it, so that nothing between here and there can answer in the host's place. A key this machine does not know yet is fetched, and recorded only once its fingerprint matches the one on the host's console.

7. **Set up the key that logs in as ADMIN.** ADMIN logs in with it. A key file goes in an agent started for it, which holds nothing else and is forwarded, as ADMIN's sudo may check the key through it: never yours, which holds your signing key. The .pub of a key your agent holds, such as one on a security key, starts no agent: the logins take that key from yours, through one connection for the run, so a security key is touched once for them all, and forward nothing, so ADMIN's sudo takes a rule or its password.

8. **Check ADMIN's sudo.** Without a password, by the key in the agent or a rule, nothing more is needed. Otherwise its password is asked for once, checked with a single attempt, kept in memory only, and handed to sudo on the host on stdin.

9. **Look at HOST.** What is done already decides which of the next steps run.

10. **Choose the commit to switch HOST to.** It does not run a configuration with secrets from this repository yet. Unless --switch-to names one, it gets a commit a key you trust has signed, as its own sync will take no other: for a private configuration the one fleetmgr install prep would install, otherwise the newest commit of main.

11. **Create or complete HOST's identity.** Its age key decrypts its secrets and its bundle key opens the bundles delivered to it. A host that fetches from the forge has its deploy keys too: the secrets key fetches its secrets, and its configuration key a private configuration. A host that takes deliveries needs neither, and its init makes none. All are made on the host and never leave it; init makes only what is missing, so a host that lacks one of them, such as the bundle key, gets that one and keeps the rest. A host without fleetmgr's tools yet runs init from the fleet-manager commit checked above, before its switch, which for a private configuration needs the key.

12. **Copy its enrollment file here.** It holds the public halves only. Copied over SSH to a host whose key is known, so it cannot be swapped on the way; the checksums must match. A file that names no bundle key stops the run.

13. **Enroll HOST in the secrets repository.** fleetmgr secrets host-enroll creates its branch, host/HOST, with its empty file encrypted to it and to your recovery recipient, each step shown. For a host enrolled with this identity whose record lacks its bundle key, or names another, it updates the record alone.

14. **Push host/HOST.** HOST fetches its branch from the forge; it accepts the commit only if it is signed by an allowed key.

   ```
   $ cd REPO && git push origin host/HOST
   ```

15. **Register HOST's deploy key, read-only.** It is how HOST fetches the private secrets repository. Read-only: a host never writes to it.

16. **Register HOST's configuration key, read-only.** Its configuration comes over SSH, from a private repository, and this key is how HOST fetches it. Read-only, like the deploy key.

17. **Deliver HOST through its registry.** fleetmgr host deliver signs HOST's manifest, the tag delivery/HOST, which names its branch of the inventory and its branch of the secrets, and pushes its file, encrypted to its bundle key alone, to its registry: from now on that is where it takes them from. When your run has no credentials for the registry, the inventory's workflow pushes the first file a few minutes later. A host moving to another registry gets this delivery at its old one, which it still fetches from. Any deploy keys it has stay registered, unused by its sync, until the end of the run.

18. **Check its configuration fits HOST as it is.** Without a reinstall, the configuration must describe the disks the machine has and boot the way it boots: a root or boot filesystem it does not have, or a UEFI boot loader on a machine without UEFI, would leave it unbootable after the switch.

19. **Check host/HOST holds the secrets the configuration declares.** After the switch the host's sync refuses a snapshot that lacks a secret the configuration declares, such as the keys of an account that takes them from its secrets. The branch is read as it is in git, without decrypting; if something is missing, this stops before the switch with the command that adds it.

20. **Warn that /etc/nixos on HOST will be replaced.** /etc/nixos belongs to the fleet's configuration: nothing it holds now is kept. This step changes nothing; it shows what is there and asks, before the switch, so that you can copy what you need first.

21. **Fetch HOST's secrets before the switch.** The new system takes its secrets, support's keys among them, from the host's snapshot of the secrets repository, which only its sync makes. So the host fetches, verifies and decrypts them now, as its sync will, with the signers file of the configuration it is switched to.

22. **Build HOST's new system.** On the host, as a unit, so that a dropped connection does not stop it. Nothing changes on the host yet.

23. **Try the new system on HOST, with a way back.** A timer is armed first: unless fleetmgr confirms the new system within TRIAL-MINUTES minutes, the host goes back to the one it runs now. Then the new system is activated, without becoming the boot default, so a reboot goes back as well.

24. **Confirm HOST works on its new system.** As USER, with nothing forwarded, as every step after this one logs in: if it can, the timer is stopped and the new system stays.

25. **Make the new system HOST's boot default.** It becomes the system profile's newest generation and the boot loader's default, as a plain switch would have made it.

26. **Take HOST's registry out of the inventory.** HOST fetches from the forge once its definition no longer sets conf.fleet.delivery. It is taken out of the host's folder: delivery.nix goes when it is the file fleetmgr wrote, otherwise the settings alone. The change is shown first, and committed once the host's configuration has no registry. The inventory must be clean, level with origin's main, and that commit signed by a key you trust.

27. **Push it.** Puts the commit on origin's main, once it checks that a key you trust signed it, as hosts check. A push that is not a fast-forward is refused: then someone else pushed first.

28. **Publish its branch.** HOST takes its own branch, host/HOST, and its last delivery is cut from it.

29. **Send HOST its last delivery.** Its registry is the only place it fetches from, so the change reaches it in a delivery: fleetmgr host deliver signs a last manifest, with the registry and id it has, for the commits that name the forge, and sends its file. When your run has no credentials for the registry, the inventory's workflow pushes it a few minutes later.

30. **Move HOST to the forge.** Once the registry has the last delivery, the host is synced: that sync takes it and switches to the configuration without a registry, and the next fetches from the forge, with its keys. Where the inventory's workflow pushes the file, it comes a few minutes after the manifest; until the registry has it, this asks every 30 seconds, for up to 20 minutes. Then it checks that /etc/nixos fetches from the forge, that the host took the commits of its last delivery, and that its sync has no notice.

31. **Move HOST to its new registry.** A host whose registry changed fetches from its old one until it runs the configuration that names the new one, and host deliver sent it that configuration there. This waits for that file (where the inventory's workflow pushes the file, it comes a few minutes after the manifest; until the registry has it, this asks every 30 seconds, for up to 20 minutes), then syncs the host, twice at most, until it has taken the delivery's commits. A host whose manifest names the registry its definition names is not moving, and nothing is done.

32. **Deliver HOST at its new registry.** fleetmgr host deliver --moved signs HOST's manifest for the registry it now runs with, and its file goes there: when your run has no credentials for the registry, the inventory's workflow pushes it a few minutes later.

33. **Check HOST takes its deliveries from there.** As the proof before a removal of deploy keys checks: /etc/nixos fetches from its delivery mirror, it took the delivery delivery/HOST names, the registry's newest file, and its commits, and its sync has no notice. Until the registry has the file this asks every 30 seconds, for up to 20 minutes; then it syncs the host once and looks again.

34. **Make /etc/nixos the configuration repository's checkout.** The sync owns /etc/nixos and fetches the repository the configuration names. What was there is deleted, and the first-boot clone, fleetmgr-bootstrap, makes the checkout at the commit the host runs and records it as the first the machine accepted.

35. **Sync HOST.** Its first sync with secrets: fetch and verify them, then its configuration.

   ```
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 USER@ADDRESS 'sudo -n systemctl start config-auto-update'
   ```

36. **Check HOST.** fleetmgr host check, as support with nothing forwarded: this also shows support works.

   ```
   $ fleetmgr host check HOST --address ADDRESS --flake FLAKE
   ```

37. **Prove HOST takes its deliveries.** Its deploy keys go only once it is shown to take its configuration and secrets from its registry: /etc/nixos fetches from its delivery mirror; the delivery it took last is the one delivery/HOST names, and, from the registry, the registry's newest file; its syncs took that delivery's commits; and its sync has no notice. Where the inventory's workflow pushes the file, it comes a few minutes after the manifest; until the registry has it, this asks every 30 seconds, for up to 20 minutes. Then it syncs the host once and looks again. When something still does not hold, the run stops here, and the keys stay.

38. **Remove HOST's deploy keys.** Asked first. Their registrations on the forge go first, as that is what ends their access, matched by the key itself; then the key files on the host; then init makes its enrollment file again, without them, and it is copied here and checked.

39. **Update its record on host/HOST.** fleetmgr secrets host-enroll updates the record alone, in a commit of its own, host-enroll: HOST, its deploy keys removed.

40. **Push host/HOST.** The record is part of the branch HOST takes its secrets from.

   ```
   $ cd REPO && git push origin host/HOST
   ```

41. **Deliver HOST again.** Its secrets branch moved, and it takes only the commit its manifest names: fleetmgr host deliver signs the manifest anew and sends its file.

It needs `ssh`, `ssh-agent`, `ssh-add`, `ssh-keygen`, `ssh-keyscan`, `git`, `sops`, `age` on the PATH; `fleetmgr doctor` says where to get them.
