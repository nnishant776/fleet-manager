<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr host reboot

Restart a host's machine over SSH, wait for it, and check it boots, lets support in and opens its secrets.

Logs in to the host as support, each time with a login of its own, never the run's shared one,
which the reboot would cut. It refuses the machine fleetmgr runs on, by its name, its address and
its machine id. It checks the host first: sudo works, no sync is running, and which system it boots
into. After you confirm, it reboots it, and waits, up to --wait, until a login works and the host
reports a new boot. Then it checks the host again: support and sudo, the system's state, that it
booted into the system it was set to, and that its secrets were decrypted at boot, which shows its
key still opens its files. If the host does not come back in time, it says so and does nothing else:
the line it prints waits again, with --after-boot, without rebooting it a second time.

```
fleetmgr host reboot [HOST] [flags]

fleetmgr host reboot pi1
fleetmgr host reboot pi1 --wait 20m
```

## Flags

| Flag | |
|---|---|
| `--flake` | A checkout or a flake reference, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to this directory's flake, then /etc/nixos |
| `--host` | A host of the configuration (hosts/\<name>) |
| `--address` | A name or IP address for SSH; defaults to the host's name |
| `--user` | The account to log in as; support by default, which has sudo without a password, so nothing needs forwarding |
| `--wait` | A duration from 1m to 2h, such as 10m or 1h; 10m by default |
| `--after-boot` | Wait for a reboot started already, from the boot with this id, then check the host, without rebooting it again; the line a stopped run prints gives it |

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.
A value that is neither given nor has a default is asked for on a terminal.

## Steps

1. **Bring the tool's clone up to date.** You named a repository, so the command works in the tool's own clone of it. It is fetched, and main's newest commit is taken only if it is signed by a key you trust and follows the commit you trusted last; the clone then stands there.

2. **Compare the checkout's keys with the ones you trust.** Commits are checked against your own copy of each repository's keys, not against the checkout's fleet/allowed_signers. A difference means the keys changed since you trusted them: expected if you changed them, worth a look if not.

3. **Make sure HOST is not this machine.** fleetmgr never reboots the machine it runs on: the run, and your way back in, would go down with it. The name, and the address ssh would connect to, are compared with this machine's.

   ```
   $ ssh -G USER@ADDRESS
   ```

4. **Check HOST first.** A login of its own as USER: sudo must work, no sync may be running, and the system it boots into is the one it will come back with. Its boot id and revision are kept, to compare after.

   ```
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=no -o ControlPath=none USER@ADDRESS 'echo "sudo=$(sudo -n true 2>/dev/null && echo ok || echo no)"; echo "state=$(systemctl is-system-running 2>/dev/null)"; echo "failed=$(systemctl --failed --no-legend --plain 2>/dev/null | cut -d'\'' '\'' -f1 | tr '\''\n'\'' '\'' '\'')"; for u in config-auto-update.service fleetmgr-delivery-fetch.service; do echo "unit=$u $(systemctl show -p ActiveState --value $u 2>/dev/null)"; done; echo "current=$(readlink -f /run/current-system)"; echo "next=$(readlink -f /nix/var/nix/profiles/system)"; echo "boot=$(cat /proc/sys/kernel/random/boot_id)"; echo "machine=$(cat /etc/machine-id 2>/dev/null)"; echo "revision=$(cat /etc/org/revision 2>/dev/null)"'
   ```

5. **Reboot HOST.** It is unreachable until it comes back. The connection dropping as it goes down is expected.

   ```
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=no -o ControlPath=none USER@ADDRESS 'sudo -n systemctl reboot'
   ```

6. **Wait for HOST to come back.** A login of its own every few seconds, until one works and the host reports a boot other than the one it was rebooted from, for up to WAIT.

   ```
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=5 -o ServerAliveInterval=5 -o ServerAliveCountMax=2 -o ControlMaster=no -o ControlPath=none USER@ADDRESS 'cat /proc/sys/kernel/random/boot_id'
   ```

7. **Check HOST after the reboot.** A login of its own as USER: sudo works, the boot is a new one, the system runs and booted into the system it was set to, and its secrets were decrypted at boot, which shows its key opens its files.

   ```
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=no -o ControlPath=none USER@ADDRESS 'echo "sudo=$(sudo -n true 2>/dev/null && echo ok || echo no)"; echo "boot=$(cat /proc/sys/kernel/random/boot_id)"; echo "state=$(systemctl is-system-running 2>/dev/null)"; echo "failed=$(systemctl --failed --no-legend --plain 2>/dev/null | cut -d'\'' '\'' -f1 | tr '\''\n'\'' '\'' '\'')"; echo "current=$(readlink -f /run/current-system)"; echo "revision=$(cat /etc/org/revision 2>/dev/null)"; sudo -n test -e /var/lib/fleet/age.key && echo enrolled=yes; [ -n "$(sudo -n find /run/secrets -mindepth 1 -print -quit 2>/dev/null)" ] && echo secrets=yes; echo "uptime=$(cut -d'\'' '\'' -f1 /proc/uptime)"'
   ```

It needs `ssh` on the PATH; `fleetmgr doctor` says where to get them.
