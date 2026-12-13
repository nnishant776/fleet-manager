<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr host check

Check a host: configuration, sync, secrets and health, without changing anything.

Logs in to the host as support, with nothing forwarded, and reports what it
runs, whether its last sync succeeded, whether a problem is recorded for
everyone to see, what its secrets snapshot holds, and whether any unit failed.
It changes nothing, so it never asks.

```
fleetmgr host check [HOST] [flags]

fleetmgr host check pi1
fleetmgr host check pi-gw --address 192.168.0.9
```

## Flags

| Flag | |
|---|---|
| `--flake` | A checkout or a flake reference, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to this directory's flake, then /etc/nixos |
| `--host` | A host of the configuration (hosts/\<name>) |
| `--address` | A name or IP address for SSH; defaults to the host's name |
| `--user` | The account to log in as; support by default, which has sudo without a password, so nothing needs forwarding |

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.
A value that is neither given nor has a default is asked for on a terminal.

## Steps

Every step runs, whatever an earlier one found; the command fails at the end
if any found a problem.

1. **Bring the tool's clone up to date.** You named a repository, so the command works in the tool's own clone of it. It is fetched, and main's newest commit is taken only if it is signed by a key you trust and follows the commit you trusted last; the clone then stands there.

2. **Compare the checkout's keys with the ones you trust.** Commits are checked against your own copy of each repository's keys, not against the checkout's fleet/allowed_signers. A difference means the keys changed since you trusted them: expected if you changed them, worth a look if not.

3. **Reach HOST.** As USER, with no agent forwarded, and only to a host whose key this machine already knows.

   ```
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'id -un; hostname'
   ```

4. **Configuration and sync.** The running system should be the revision its checkout holds, and the last sync should have succeeded.

   ```
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'r=$(cat /etc/org/revision); h=$(git -C /etc/nixos rev-parse HEAD 2>/dev/null || echo none); s=$(systemctl show -p ActiveState --value config-auto-update.service 2>/dev/null); echo "$r $h $s"'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'test -d /etc/nixos/.git || { echo none; exit 0; }; git -C /etc/nixos status --porcelain | wc -l'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'systemctl show -p LoadState,Result,ExecMainExitTimestamp --value config-auto-update.service; m=$(systemctl show -p ExecMainExitTimestampMonotonic --value config-auto-update.service); echo "age $m $(cut -d'\'' '\'' -f1 /proc/uptime)"; echo "now $(systemctl show -p ActiveState --value config-auto-update.service) $(systemctl show -p ExecMainStartTimestamp --value config-auto-update.service)"; echo "trigger $(systemctl show -p TriggeredBy --value config-auto-update.service)"; if systemctl cat fleetmgr-delivery-fetch.service >/dev/null 2>&1; then echo delivery; sudo -n cat /var/lib/fleet-sync/delivery/last 2>/dev/null | sed '\''s/^/delivery /'\''; fi'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'systemctl cat config-auto-update.timer >/dev/null 2>&1 || { if systemctl cat config-auto-update.service >/dev/null 2>&1; then echo by-hand; else echo none; fi; exit 0; }; systemctl is-active config-auto-update.timer || true; systemctl is-enabled config-auto-update.timer 2>/dev/null || true'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'cat /var/lib/fleet-sync/status 2>/dev/null || true'
   ```

5. **Secrets.** The snapshot names the secrets commit the host last accepted; /run/secrets holds what activation decrypted.

   ```
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'sudo -n test -d /var/lib/fleet || { echo none; exit 0; }; if sudo -n readlink /var/lib/fleet/secrets; then sudo -n cat /var/lib/fleet/secrets/manifest 2>/dev/null || true; else echo missing; fi'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'cat /var/lib/fleet-sync/user-problems 2>/dev/null || true'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'sudo -n find -H /run/secrets /run/secrets-for-users -mindepth 1 ! -type d -printf '\''%P\n'\'' 2>/dev/null | sort -u'
   ```

6. **Post-quantum keys.** A file encrypted to a classic age key could be opened by a quantum computer later, from a copy taken today. The files of the host's secrets snapshot are read for the keys they are encrypted to; one that names a classic key is reported.

7. **Delivery.** HOST fetches from a store: its manifest, the store's newest version for it, and what the host last accepted.

8. **Health.** A failed unit is worth knowing about before changing anything else.

   ```
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300 -o ServerAliveInterval=10 USER@ADDRESS 'systemctl is-system-running || true; systemctl --failed --no-legend --plain | cut -d'\'' '\'' -f1'
   ```

It needs `ssh`, `nix` on the PATH; `fleetmgr doctor` says where to get them.
