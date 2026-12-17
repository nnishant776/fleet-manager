<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->

# fleetmgr install

Install a host from the configuration onto this machine's disks, from the installer.

Run on a machine booted from the NixOS installer. fleetmgr checks the network,
helps pick the host and the disks to erase, says what os-install will ask for,
then runs os-install, which erases the disks, installs, and creates the host's
identity when it fetches secrets. Afterwards it checks the new disk and lists
what follows the first boot. The flags are os-install's. A host that takes its configuration
from a registry, which fleetmgr install prep's line names with --delivery, is installed from its file there:
os-install waits until the file is there and opens, and checks it with the line before it erases anything.
With --delivery-file \<path> added to that line, it takes the host's file from the path instead, one
fleetmgr host deliver --protocol file wrote, for example on a USB stick: for an install while the
registry is down. It is checked the same way.

```
fleetmgr install [HOST] [flags]

fleetmgr install
fleetmgr install -H laptop1 -d /dev/nvme0n1
fleetmgr install -H nas1 -d main=/dev/nvme0n1 -d data=/dev/sda --enroll-out /media/usb/nas1.enroll
```

## Flags

| Flag | |
|---|---|
| `--flake` | A checkout or a flake reference, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; defaults to this directory's flake, then /etc/nixos |
| `-H`, `--host` | The host to install (hosts/\<name>); chosen from a list when not given |
| `-d`, `--disk` | [NAME=]DEVICE for a disk of the host's layout, as os-install takes it; chosen from a list when not given; may be given more than once |
| `--identity` | An identity document from 'fleetmgr-identity --export' on the old install, instead of a new identity |
| `--no-enroll` | Do not wait for the host to be enrolled; it retries after boot |
| `--enroll-out` | A path, for example on a mounted USB stick |
| `--rev` | A full commit hash from fleetmgr install prep: os-install comes from it, not from main |
| `--unpinned` | Install a private host's newest commit with the newest os-install, as before fleetmgr install prep; refused otherwise |
| `--delivery` | From fleetmgr install prep's line, for a host that takes its configuration from a registry: it is installed from its file there, checked, instead of from the forge |
| `--delivery-id` | From the same line: the host's id at its registry |
| `--signers-sha256` | From the same line: the SHA-256 of fleet/allowed_signers in the pinned commit, which the host's file is checked with |
| `--delivery-file` | With --delivery: a path to the host's file, written by fleetmgr host deliver --protocol file, taken instead of the registry's and checked the same way |

Every command also takes `--dry-run` (show every step and command; look, but
change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.
A value that is neither given nor has a default is asked for on a terminal.

## Steps

1. **Bring the tool's clone up to date.** You named a repository, so the command works in the tool's own clone of it. It is fetched, and main's newest commit is taken only if it is signed by a key you trust and follows the commit you trusted last; the clone then stands there.

2. **Compare the checkout's keys with the ones you trust.** Commits are checked against your own copy of each repository's keys, not against the checkout's fleet/allowed_signers. A difference means the keys changed since you trusted them: expected if you changed them, worth a look if not.

3. **Check this is the NixOS installer.** An install erases disks. Anywhere but a machine booted from the installer, a typo, or an older fleetmgr that takes a subcommand for a host name, would start one on the machine you are on.

4. **Check what is installed.** An install should run, and install, only commits whose signatures were checked on your machine: fleetmgr install prep there checks them and prints the line that pins them. Otherwise it takes what main has now, which anyone who can push could have changed.

5. **Check the network.** Everything comes over the network: the configuration and fleet-manager, and the packages from the binary cache. A cable usually works by itself; Wi-Fi needs joining.

6. **Choose the host.** Each directory under hosts/ is one machine's configuration, and the name it will have.

7. **Look at HOST.** What os-install will do: the disks the layout names, whether they are encrypted, and whether the host needs enrolling. os-install reads the same again.

8. **Choose the disks.** Each disk the layout names needs a device on this machine. Everything on those devices is erased. The disk the installer runs from is never offered.

9. **Install HOST.** os-install does the rest, and asks for what it needs: the host name typed out before it erases anything, and the disk passphrase twice when the disks are encrypted. It partitions, formats and mounts the disks at /mnt, installs onto them, and creates the host's identity when it fetches secrets. Then, for a host that fetches secrets, it shows the enrollment file's path and SHA-256, and waits while you enroll the host, unless --no-enroll is given.

10. **Check the new disk.** What is on it before the reboot: the installed system and, for a host that fetches secrets, its identity.

11. **Reboot.** The machine is ready to start from its own disk.

It needs `nix` on the PATH; `fleetmgr doctor` says where to get them.
