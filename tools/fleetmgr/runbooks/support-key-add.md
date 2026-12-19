<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr support-key add

Let one more key open a host's support account, testing it before you rely on it.

support has sudo without a password, so each key it takes is root on the host.
This makes a key, unless the file is there: on a hardware security key
(a touch on every login, and its PIN when you load it into your agent), or a
software key with a passphrase, classic (Ed25519) or post-quantum
(ML-DSA-44 with Ed25519, OpenSSH 10.5 or later at both ends). It first checks
that support lets you in now, then adds the key beside the keys support takes
already, wherever the host takes them from: its configuration
(conf.fleet.support.sshKeys, committed, pushed and published) or its secrets
(fleetmgr secrets user-keys, pushed). It syncs the host with a key that works,
and tests the new key: a login with it alone, then sudo. A hardware key is
tested with its handle file, then you load it into your agent yourself
(ssh-add -K, with -t for a time limit if you want one), and once your agent
holds it, it is tested from there and the handle file is deleted: with the
security key and a touch it would open support without the PIN. fleetmgr
never loads a key into your agent.

```
fleetmgr support-key add [HOST] [flags]

fleetmgr support-key add pi1 --key ~/.ssh/fleet_support_yubikey --kind hardware
fleetmgr support-key add pi1 --key ~/.ssh/fleet_support_backup --kind software --login-key ~/.ssh/fleet_support_yubikey.pub
```

## Flags

| Flag | |
|---|---|
| `--flake` | A checkout or a flake reference, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to this directory's flake, then /etc/nixos |
| `--host` | A host of the configuration (hosts/\<name>) |
| `--repo` | Your clone of the secrets repository, left on main, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to FLEETMGR_SECRETS_REPO, then this directory |
| `--recovery` | Your passphrase-encrypted age identity (age -p). Empty: sops uses SOPS_AGE_KEY_FILE or SOPS_AGE_KEY |
| `--address` | A name or IP address for SSH; defaults to the host's name |
| `--key` | A private key file; made unless it, or its .pub, is there |
| `--kind` | hardware (a FIDO2 security key: a touch on every login, its PIN when you load it), software (Ed25519, with a passphrase) or pq (post-quantum, ML-DSA-44 with Ed25519, with a passphrase); hardware by default |
| `--from` | Addresses or networks for sshd's from=, such as 192.0.2.0/24; empty for anywhere |
| `--login-key` | A private key file, or the .pub of a key your agent holds; empty for your usual login, with your agent and SSH settings |

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.
A value that is neither given nor has a default is asked for on a terminal.

## Steps

1. **Bring the tool's clone up to date.** You named a repository, so the command works in the tool's own clone of it. It is fetched, and main's newest commit is taken only if it is signed by a key you trust and follows the commit you trusted last; the clone then stands there.

2. **Compare the checkout's keys with the ones you trust.** Commits are checked against your own copy of each repository's keys, not against the checkout's fleet/allowed_signers. A difference means the keys changed since you trusted them: expected if you changed them, worth a look if not.

3. **Check the inventory.** The keys are changed in HOST's folder, in commits on top of the inventory's main, so the checkout must be clean, level with origin's main, and that commit signed by a key you trust, before anything is made.

4. **Check support lets you in now.** Before anything changes: a way in that works, to come back by if a step goes wrong.

   ```
   $ ssh -v -o ForwardAgent=no -o ConnectTimeout=10 -o ControlMaster=no -o ControlPath=none -o IdentitiesOnly=yes -o PreferredAuthentications=publickey -o BatchMode=no -o StrictHostKeyChecking=yes -o PasswordAuthentication=no -o KbdInteractiveAuthentication=no -i LOGIN-KEY-FILE support@ADDRESS 'sudo -n id -u'
   $ ssh -v -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=no -o ControlPath=none support@ADDRESS 'sudo -n id -u'
   ```

5. **Check the security key has a PIN.** Only for a hardware key. A key kept on the security key loads into an agent only after its PIN; with no PIN set, whoever holds the security key loads it. Making the key uses whichever security key you touch, so each one plugged in must have a PIN.

   ```
   $ fido2-token -L
   $ fido2-token -I DEVICE
   ```

6. **Make the new key.** A hardware key keeps its private half on the security key: making it asks for the PIN and a touch, and every login for a touch. A software key gets a passphrase.

7. **Add the new key beside the others.** The keys support takes now stay, so the host can be reached whichever way the next steps go.

8. **Push the inventory, with the new key.** Puts the commit on origin's main, once it checks that a key you trust signed it, as hosts check. A push that is not a fast-forward is refused: then someone else pushed first.

9. **Publish HOST's branch of the inventory, with the new key.** The host fetches its own branch, host/HOST, not main. Only that branch is cut, checked to build from its own files alone, signed and pushed.

10. **Deliver the hosts that fetch from a registry.** A host whose conf.fleet.delivery.url is set takes only the secrets commit its manifest names, so fleetmgr host deliver signs the manifest anew and uploads the host's bundle. A host without a registry fetches the branch itself, and is left as it is.

11. **Sync HOST.** It picks up the change. The login is one that works now: the new key is only tested after this.

   ```
   $ ssh -v -o ForwardAgent=no -o ConnectTimeout=10 -o ControlMaster=no -o ControlPath=none -o IdentitiesOnly=yes -o PreferredAuthentications=publickey -o BatchMode=no -o StrictHostKeyChecking=yes -o PasswordAuthentication=no -o KbdInteractiveAuthentication=no -i LOGIN-KEY-FILE support@ADDRESS 'sudo -n systemctl start config-auto-update'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 support@ADDRESS 'sudo -n systemctl start config-auto-update'
   ```

12. **Test the new key.** With the new key alone: the host must accept it, and sudo must work. Until then no other key is taken out.

   ```
   $ ssh -v -o ForwardAgent=no -o ConnectTimeout=10 -o ControlMaster=no -o ControlPath=none -o IdentitiesOnly=yes -o PreferredAuthentications=publickey -o BatchMode=no -o StrictHostKeyChecking=yes -o PasswordAuthentication=no -o KbdInteractiveAuthentication=no -i KEY-FILE support@ADDRESS 'sudo -n id -u'
   ```

13. **Load the new key into your agent.** Logins then take a touch, with the PIN asked once, when you load it. The handle file goes: with the security key and a touch it opens support without the PIN. fleetmgr never loads a key into your agent, nor picks how long your agent keeps it.

   ```
   $ ssh-add -L
   $ ssh -v -o ForwardAgent=no -o ConnectTimeout=10 -o ControlMaster=no -o ControlPath=none -o IdentitiesOnly=yes -o PreferredAuthentications=publickey -o BatchMode=yes -i KEY-FILE support@ADDRESS 'sudo -n id -u'
   ```

It needs `ssh`, `ssh-keygen`, `ssh-add` on the PATH; `fleetmgr doctor` says where to get them.
