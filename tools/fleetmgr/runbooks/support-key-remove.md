<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr support-key remove

Stop a key opening a host's support account, once another key is proven.

First a login as support with another key, one you still hold: the host must
accept that key, not the one to remove, and sudo must work. Only then is the
key taken out, wherever the host takes support's keys from: its configuration
(conf.fleet.support.sshKeys, committed, pushed and published) or its secrets
(fleetmgr secrets user-keys, pushed). The host syncs, the other key is tried
again, and the removed key must be refused. The last key is never removed: a
change that would leave support no key is refused.

```
fleetmgr support-key remove [HOST] [flags]

fleetmgr support-key remove pi1 --key ~/.ssh/old_key.pub
fleetmgr support-key remove pi1 --key ~/.ssh/old_key.pub --login-key ~/.ssh/fleet_support_yubikey.pub
```

## Flags

| Flag | |
|---|---|
| `--flake` | A checkout or a flake reference, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to this directory's flake, then /etc/nixos |
| `--host` | A host of the configuration (hosts/\<name>) |
| `--repo` | Your clone of the secrets repository, left on main, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to FLEETMGR_SECRETS_REPO, then this directory |
| `--recovery` | Your passphrase-encrypted age identity (age -p). Empty: sops uses SOPS_AGE_KEY_FILE or SOPS_AGE_KEY |
| `--address` | A name or IP address for SSH; defaults to the host's name |
| `--key` | Its .pub, or the private key file beside it |
| `--login-key` | A private key file, or the .pub of a key your agent holds; empty for your usual login, with your agent and SSH settings |

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.
A value that is neither given nor has a default is asked for on a terminal.

## Steps

1. **Bring the tool's clone up to date.** You named a repository, so the command works in the tool's own clone of it. It is fetched, and main's newest commit is taken only if it is signed by a key you trust and follows the commit you trusted last; the clone then stands there.

2. **Compare the checkout's keys with the ones you trust.** Commits are checked against your own copy of each repository's keys, not against the checkout's fleet/allowed_signers. A difference means the keys changed since you trusted them: expected if you changed them, worth a look if not.

3. **Check the inventory.** The keys are changed in HOST's folder, in commits on top of the inventory's main, so the checkout must be clean, level with origin's main, and that commit signed by a key you trust, before anything is made.

4. **Check another key lets support in.** The key to remove must not be the only way in: support must let you in with a key you keep, and sudo must work.

   ```
   $ ssh -v -o ForwardAgent=no -o ConnectTimeout=10 -o ControlMaster=no -o ControlPath=none -o IdentitiesOnly=yes -o PreferredAuthentications=publickey -o BatchMode=no -o StrictHostKeyChecking=yes -o PasswordAuthentication=no -o KbdInteractiveAuthentication=no -i LOGIN-KEY-FILE support@ADDRESS 'sudo -n id -u'
   $ ssh -v -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=no -o ControlPath=none support@ADDRESS 'sudo -n id -u'
   ```

5. **Remove the key.** Until it is gone, whoever holds it is root on HOST.

6. **Push the inventory, without the key.** Puts the commit on origin's main, once it checks that a key you trust signed it, as hosts check. A push that is not a fast-forward is refused: then someone else pushed first.

7. **Publish HOST's branch of the inventory, without the key.** The host fetches its own branch, host/HOST, not main. Only that branch is cut, checked to build from its own files alone, signed and pushed.

8. **Deliver the hosts that fetch from a registry.** A host whose conf.fleet.delivery.url is set takes only the secrets commit its manifest names, so fleetmgr host deliver signs the manifest anew and uploads the host's bundle. A host without a registry fetches the branch itself, and is left as it is.

9. **Sync HOST.** It picks up the change. The login is one that works now: the new key is only tested after this.

   ```
   $ ssh -v -o ForwardAgent=no -o ConnectTimeout=10 -o ControlMaster=no -o ControlPath=none -o IdentitiesOnly=yes -o PreferredAuthentications=publickey -o BatchMode=no -o StrictHostKeyChecking=yes -o PasswordAuthentication=no -o KbdInteractiveAuthentication=no -i LOGIN-KEY-FILE support@ADDRESS 'sudo -n systemctl start config-auto-update'
   $ ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 support@ADDRESS 'sudo -n systemctl start config-auto-update'
   ```

10. **Check another key lets support in.** The key to remove must not be the only way in: support must let you in with a key you keep, and sudo must work.

   ```
   $ ssh -v -o ForwardAgent=no -o ConnectTimeout=10 -o ControlMaster=no -o ControlPath=none -o IdentitiesOnly=yes -o PreferredAuthentications=publickey -o BatchMode=no -o StrictHostKeyChecking=yes -o PasswordAuthentication=no -o KbdInteractiveAuthentication=no -i LOGIN-KEY-FILE support@ADDRESS 'sudo -n id -u'
   $ ssh -v -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=no -o ControlPath=none support@ADDRESS 'sudo -n id -u'
   ```

11. **Check the removed key is refused.** The change is done only when the key no longer opens support.

   ```
   $ ssh -v -o ForwardAgent=no -o ConnectTimeout=10 -o ControlMaster=no -o ControlPath=none -o IdentitiesOnly=yes -o PreferredAuthentications=publickey -o IdentityAgent=none -o BatchMode=yes -i KEY-FILE support@ADDRESS true
   ```

It needs `ssh` on the PATH; `fleetmgr doctor` says where to get them.
