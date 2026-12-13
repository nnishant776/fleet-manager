<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr host secret

Add or change a host secret: encrypt, commit, push, and declare it in the host's configuration.

Encrypts one value into hosts/\<host>.yaml on the host's branch of the secrets
repository, host/\<host>, to the recipients the file has already, then commits
and pushes the branch. The value is typed hidden,
read from standard input, or, with --from-host, read off the host where it
is kept today, so it never appears on screen. Then it declares the secret in
the host's folder of the inventory, sops.secrets."\<name>" = { }, where the
folder declares its secrets or else in secrets.nix, checks the host still
evaluates, commits it once you agree, pushes it and publishes the host's
branch; a secret declared already is left as it is. Without an inventory to
write to (--inventory) it shows the line instead. With --sync it syncs the
host and checks the secret arrived.

With --remove it takes the declaration out of the host's folder instead, and
touches no secret: the encrypted value stays in hosts/\<host>.yaml.

```
fleetmgr host secret [HOST] [NAME] [flags]

fleetmgr host secret pi1 wifi/home
fleetmgr host secret pi1 hotspot/wls1a2b3c4d5e6f --from-host /var/lib/hotspot/wls1a2b3c4d5e6f
printf %s "$psk" | fleetmgr host secret pi-gw wifi/home --value-stdin --yes
fleetmgr host secret pi1 wifi/old --remove --inventory inventory
```

## Flags

| Flag | |
|---|---|
| `--repo` | Your clone of the secrets repository, left on main, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to FLEETMGR_SECRETS_REPO, then this directory |
| `--recovery` | Your passphrase-encrypted age identity (age -p). Empty: sops uses SOPS_AGE_KEY_FILE or SOPS_AGE_KEY |
| `--host` | The host's name: lowercase letters, digits and '-' |
| `--name` | Its key in hosts/\<host>.yaml, and its file under /run/secrets: letters, digits, - and _, with / to group secrets, as hotspot/wls1a2b3c4d5e6f |
| `--remove` | Take sops.secrets."\<name>" out of the host's folder of the inventory; the encrypted value stays in hosts/\<host>.yaml |
| `--from-host` | A file on the host that holds the value today; empty to type it |
| `--value-stdin` | read the value from standard input, instead of being asked. Hidden as you type; trailing newlines are dropped |
| `--address` | A name or IP address for SSH; defaults to the host's name |
| `--user` | The account to log in as; support by default, which has sudo without a password |
| `--sync` | Sync the host after pushing and check the secret arrived (its configuration must use it already) |
| `--inventory` | Your inventory, a checkout or the name of the tool's clone, to tell whether a host whose branch is pushed fetches from a store, and to deliver it if so; by default FLEETMGR_FLAKE, then the tool's clone of the inventory whose keys sign the secrets repository |
| `--override` | Where a setting is also set outside the host's files, or in a way fleetmgr does not change in place, write a lib.mkForce that takes its place; --yes alone does not |

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.
A value that is neither given nor has a default is asked for on a terminal.

## Steps

1. **Bring the tool's clone up to date.** You named a repository, so the command works in the tool's own clone of it. It is fetched, and main's newest commit is taken only if it is signed by a key you trust and follows the commit you trusted last; the clone then stands there.

2. **Open the secrets repository.** The change builds on the host's branch and encrypts for the recipients that branch names, so git must check its signatures against keys a pushed commit cannot change. New files are encrypted to the host and to your recovery recipient, which fleetmgr setup caches.

   ```
   $ cd REPO && git rev-parse --git-dir
   $ cd REPO && sh -c 'f="$(git config --get gpg.ssh.allowedSignersFile)" || exit 0
case "$f" in \~/*) f="$HOME/${f#\~/}" ;; esac
case "$f" in /*) ;; *) f="$(git rev-parse --show-toplevel)/$f" ;; esac
if [ "$(git -C "$(dirname "$f")" rev-parse --is-inside-work-tree 2>/dev/null)" = true ]; then echo "inside $f"; fi'
   $ cd REPO && git config --local --default '' --get core.hooksPath
   ```

3. **Look up host/HOST.** A host's branch is host/\<name>; a host that has none is not enrolled.

4. **Find HOST in the inventory.** Where the secret is to be declared. If it is not declared yet, or is to be removed, the checkout must be clean, level with origin's main, and that commit signed by a key you trust, before anything is written.

5. **Read the current value off HOST.** As USER, with nothing forwarded; the value is kept in memory and never shown.

   ```
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'sudo -n cat FROM-HOST'
   ```

6. **Unlock your recovery identity.** Decrypted into this run's memory only, for the sops commands below. age asks for its passphrase.

   ```
   $ age -d RECOVERY
   ```

7. **Open a worktree of BRANCH.** The change is made in a temporary worktree of the branch, so that your checkout stays on main and the commit holds this change and nothing else. It goes away at the end, or when the run stops.

8. **Encrypt it into hosts/HOST.yaml.** The file keeps its recipients, HOST and your recovery key. An existing value of the same name is replaced; a name that would replace a group of secrets, or go under a value, is refused.

9. **Commit.** Signed with your key, if this checkout signs; hosts accept only signed commits. Push the branch afterwards.

10. **Remove the worktree.** It was only for this change; the commit is on BRANCH in your clone.

   ```
   $ cd REPO && git worktree remove --force WORK
   ```

11. **Push host/HOST.** HOST fetches its branch on its next sync, which checks the commit is signed by an allowed key.

   ```
   $ cd REPO && git push origin host/HOST
   ```

12. **Declare it in HOST's configuration.** A host only decrypts secrets its configuration declares: sops.secrets."NAME" = { }, where the folder declares its secrets, or in secrets.nix. The host is evaluated to check it, the change is shown, and committed only once you agree. With --remove, the declaration is taken out instead.

13. **Push the inventory.** Puts the commit on origin's main. A push that is not a fast-forward is refused: then someone else pushed first.

14. **Publish HOST's branch of the inventory.** The host fetches its own branch, host/HOST, not main. Only that branch is cut, checked to build from its own files alone, signed and pushed.

15. **Deliver the hosts that fetch from a store.** A host whose conf.fleet.delivery.url is set takes only the secrets commit its manifest names, so fleetmgr deliver signs the manifest anew and uploads the host's bundle. A host without a store fetches the branch itself, and is left as it is.

16. **Use it in HOST's configuration.** A host only decrypts secrets its configuration declares. Unless it already does, add this to a file of hosts/HOST/, commit and push:

   > sops.secrets."NAME" = { };   # decrypted to /run/secrets/NAME (root, 0400)
   > # and point the option that needs it at config.sops.secrets."NAME".path;
   > # restartUnits = [ "\<unit>.service" ] restarts a service when the value changes.

17. **Sync HOST.** It fetches the new secrets commit and its configuration, and activation decrypts the secret.

   ```
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'sudo -n systemctl start config-auto-update'
   ```

18. **Check the secret arrived.** sops writes it to /run/secrets when the configuration declares it.

   ```
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'sudo -n stat -L -c '\''%U %a'\'' /run/secrets/NAME 2>/dev/null || echo missing'
   ```

It needs `git`, `sops`, `age` on the PATH; `fleetmgr doctor` says where to get them.
