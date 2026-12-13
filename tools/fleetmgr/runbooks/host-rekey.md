<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr host rekey

Give an enrolled host a new, post-quantum age key over SSH, never leaving it a file it cannot open.

Moves an enrolled host to a new age key, made on the host with age-keygen -pq,
logging in as support with nothing forwarded. The host keeps its old key until
it has shown that every file of its secrets opens with the new key alone.

It checks the host first: support logs in, the checks of fleetmgr host check
pass, and every file of the host opens. Then fleetmgr-secrets-sync rekey makes
the new key on the host, beside the old one, and rewrites the enrollment file,
which is copied here over SSH and checked against the hash the host printed.
The host's files are re-encrypted to the new key, as fleetmgr secrets
host-rekey does, with the recovery recipient kept; the commit is signed and
the host's branch pushed after you confirm. The deploy keys do not change. The
host syncs, a new support login and sudo are tested, and the host shows that
every file opens with the new key alone. The sync keeps the snapshot of the
secrets the host last started with, to go back to, so the host must also have
started with the new files, and its sync, run once more, must have dropped the
snapshots before them. Only then does fleetmgr-secrets-sync rekey --finish drop
the old key, and the login is tested once more. At the end it reports that
none of the host's files names the old key.

If a step fails, the old key is still on the host and every file still opens.
The same command, run again, carries on from where it stopped. A host whose
key is post-quantum already, with its files encrypted to it, is only checked.

```
fleetmgr host rekey [HOST] [flags]

fleetmgr host rekey pi1
fleetmgr host rekey pi1 --address 192.0.2.10 --repo secrets
```

## Flags

| Flag | |
|---|---|
| `--flake` | A checkout or a flake reference, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to this directory's flake, then /etc/nixos |
| `--host` | A host of the configuration (hosts/\<name>) |
| `--address` | A name or IP address for SSH; defaults to the host's name |
| `--user` | The account to log in as; support by default, which has sudo without a password, so nothing needs forwarding |
| `--repo` | Your clone of the secrets repository, left on main, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to FLEETMGR_SECRETS_REPO, then this directory |
| `--recovery` | Your passphrase-encrypted age identity (age -p). Empty: sops uses SOPS_AGE_KEY_FILE or SOPS_AGE_KEY |
| `--inventory` | Your inventory, a checkout or the name of the tool's clone, to tell whether a host whose branch is pushed fetches from a store, and to deliver it if so; by default FLEETMGR_FLAKE, then the tool's clone of the inventory whose keys sign the secrets repository |

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.
A value that is neither given nor has a default is asked for on a terminal.

## Steps

1. **Bring the tool's clone up to date.** You named a repository, so the command works in the tool's own clone of it. It is fetched, and main's newest commit is taken only if it is signed by a key you trust and follows the commit you trusted last; the clone then stands there.

2. **Compare the checkout's keys with the ones you trust.** Commits are checked against your own copy of each repository's keys, not against the checkout's fleet/allowed_signers. A difference means the keys changed since you trusted them: expected if you changed them, worth a look if not.

3. **Reach HOST.** As USER, with no agent forwarded, and only to a host whose key this machine already knows.

   ```
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'id -un; hostname'
   ```

4. **Open the secrets repository.** The change builds on the host's branch and encrypts for the recipients that branch names, so git must check its signatures against keys a pushed commit cannot change. New files are encrypted to the host and to your recovery recipient, which fleetmgr setup caches.

   ```
   $ cd REPO && git rev-parse --git-dir
   $ cd REPO && sh -c 'f="$(git config --get gpg.ssh.allowedSignersFile)" || exit 0
case "$f" in \~/*) f="$HOME/${f#\~/}" ;; esac
case "$f" in /*) ;; *) f="$(git rev-parse --show-toplevel)/$f" ;; esac
if [ "$(git -C "$(dirname "$f")" rev-parse --is-inside-work-tree 2>/dev/null)" = true ]; then echo "inside $f"; fi'
   $ cd REPO && git config --local --default '' --get core.hooksPath
   ```

5. **Look up host/HOST.** A host's branch is host/\<name>; a host that has none is not enrolled.

6. **Look at HOST's key.** fleetmgr-secrets-sync rekey --status says, changing nothing, whether a move is under way and which of the host's files open with which key. A run that stopped is carried on from where it stopped.

7. **Check HOST first.** Nothing changes on a host that is not well: the checks of fleetmgr host check must pass, and every file of the host must open with the key it has today.

   ```
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'r=$(cat /etc/org/revision); h=$(git -C /etc/nixos rev-parse HEAD 2>/dev/null || echo none); s=$(systemctl show -p ActiveState --value config-auto-update.service 2>/dev/null); echo "$r $h $s"'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'test -d /etc/nixos/.git || { echo none; exit 0; }; git -C /etc/nixos status --porcelain | wc -l'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'systemctl show -p LoadState,Result,ExecMainExitTimestamp --value config-auto-update.service; m=$(systemctl show -p ExecMainExitTimestampMonotonic --value config-auto-update.service); echo "age $m $(cut -d'\'' '\'' -f1 /proc/uptime)"; echo "now $(systemctl show -p ActiveState --value config-auto-update.service) $(systemctl show -p ExecMainStartTimestamp --value config-auto-update.service)"; echo "trigger $(systemctl show -p TriggeredBy --value config-auto-update.service)"; if systemctl cat fleetmgr-delivery-fetch.service >/dev/null 2>&1; then echo delivery; sudo -n cat /var/lib/fleet-sync/delivery/last 2>/dev/null | sed '\''s/^/delivery /'\''; fi'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'systemctl cat config-auto-update.timer >/dev/null 2>&1 || { if systemctl cat config-auto-update.service >/dev/null 2>&1; then echo by-hand; else echo none; fi; exit 0; }; systemctl is-active config-auto-update.timer || true; systemctl is-enabled config-auto-update.timer 2>/dev/null || true'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'cat /var/lib/fleet-sync/status 2>/dev/null || true'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'sudo -n test -d /var/lib/fleet || { echo none; exit 0; }; if sudo -n readlink /var/lib/fleet/secrets; then sudo -n cat /var/lib/fleet/secrets/manifest 2>/dev/null || true; else echo missing; fi'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'cat /var/lib/fleet-sync/user-problems 2>/dev/null || true'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'sudo -n find -H /run/secrets /run/secrets-for-users -mindepth 1 ! -type d -printf '\''%P\n'\'' 2>/dev/null | sort -u'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'systemctl is-system-running || true; systemctl --failed --no-legend --plain | cut -d'\'' '\'' -f1'
   ```

8. **Make the new key on HOST.** fleetmgr-secrets-sync rekey makes a post-quantum key and puts it before the old one in age.key, so that the host opens files sealed to either; the old key is also kept alone, as age.key.old. It rewrites the enrollment file for the new key and prints the file's sha256. Run again, it reuses the key it made.

   ```
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'sudo -n fleetmgr-secrets-sync rekey --state /var/lib/fleet --host HOST'
   ```

9. **Copy HOST's enrollment file.** Over SSH, then checked against the hash the host printed. It names the new key, and the same deploy keys as the record on the host's branch.

10. **Re-encrypt HOST's files to its new key.** As fleetmgr secrets host-rekey does: in the host's own file and its users' files the old recipient is replaced by the new one, and the recovery recipient stays; the files of users the host lists are re-encrypted on their own branches. The enrollment record is replaced, and the commit is signed. The deploy keys have not changed, so there is none to register.

11. **Push the branches.** The branches of the users whose files were re-encrypted go first, then host/HOST: the host fetches its branch on its next sync, which checks the commits are signed by an allowed key.

12. **Deliver the hosts that fetch from a store.** A host whose conf.fleet.delivery.url is set takes only the secrets commit its manifest names, so fleetmgr deliver signs the manifest anew and uploads the host's bundle. A host without a store fetches the branch itself, and is left as it is.

13. **Sync HOST.** As fleetmgr host sync does: the host fetches the re-encrypted files, which it opens with either key, and activates with them.

14. **Test HOST with the new key.** A new support login must work, and sudo; the checks of fleetmgr host check must pass; and on the host, every file must open with the new key alone. Until all of that holds, the old key stays.

   ```
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=no -o ControlPath=none USER@ADDRESS 'sudo -n id -u'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'r=$(cat /etc/org/revision); h=$(git -C /etc/nixos rev-parse HEAD 2>/dev/null || echo none); s=$(systemctl show -p ActiveState --value config-auto-update.service 2>/dev/null); echo "$r $h $s"'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'test -d /etc/nixos/.git || { echo none; exit 0; }; git -C /etc/nixos status --porcelain | wc -l'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'systemctl show -p LoadState,Result,ExecMainExitTimestamp --value config-auto-update.service; m=$(systemctl show -p ExecMainExitTimestampMonotonic --value config-auto-update.service); echo "age $m $(cut -d'\'' '\'' -f1 /proc/uptime)"; echo "now $(systemctl show -p ActiveState --value config-auto-update.service) $(systemctl show -p ExecMainStartTimestamp --value config-auto-update.service)"; echo "trigger $(systemctl show -p TriggeredBy --value config-auto-update.service)"; if systemctl cat fleetmgr-delivery-fetch.service >/dev/null 2>&1; then echo delivery; sudo -n cat /var/lib/fleet-sync/delivery/last 2>/dev/null | sed '\''s/^/delivery /'\''; fi'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'systemctl cat config-auto-update.timer >/dev/null 2>&1 || { if systemctl cat config-auto-update.service >/dev/null 2>&1; then echo by-hand; else echo none; fi; exit 0; }; systemctl is-active config-auto-update.timer || true; systemctl is-enabled config-auto-update.timer 2>/dev/null || true'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'cat /var/lib/fleet-sync/status 2>/dev/null || true'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'sudo -n test -d /var/lib/fleet || { echo none; exit 0; }; if sudo -n readlink /var/lib/fleet/secrets; then sudo -n cat /var/lib/fleet/secrets/manifest 2>/dev/null || true; else echo missing; fi'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'cat /var/lib/fleet-sync/user-problems 2>/dev/null || true'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'sudo -n find -H /run/secrets /run/secrets-for-users -mindepth 1 ! -type d -printf '\''%P\n'\'' 2>/dev/null | sort -u'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'systemctl is-system-running || true; systemctl --failed --no-legend --plain | cut -d'\'' '\'' -f1'
   ```

15. **Let HOST put away the snapshots that need the old key.** The host's sync keeps the snapshot of the secrets the host last started with, and goes back to it when a system fails to start with a newer one; the host then boots with it too. So the old key stays until the sync has recorded that the host started with the re-encrypted files, and keeps no snapshot that only the old key opens. The sync drops the older snapshots at its next run after that, which this starts when it is needed.

16. **Drop the old key on HOST.** fleetmgr-secrets-sync rekey --finish checks again, by itself, that every file of every snapshot the host keeps, the one in use and those the sync could go back to, opens with the new key alone, and only then removes the old key, from age.key and age.key.old.

   ```
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'sudo -n fleetmgr-secrets-sync rekey --state /var/lib/fleet --host HOST --finish'
   ```

17. **Test a new login once more.** With the old key gone: support must still log in, sudo must work, and every file must still open.

   ```
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=no -o ControlPath=none USER@ADDRESS 'sudo -n id -u'
   ```

18. **Report.** What the host's files on the secrets repository are encrypted to now.

It needs `ssh`, `git`, `sops`, `age` on the PATH; `fleetmgr doctor` says where to get them.
