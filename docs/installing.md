# 2. Installing a machine

<!-- book:top — written by `fleetmgr docs` from SUMMARY.md and the headings; do not edit -->
[← 1. How it works](how-it-works.md) · [Contents](README.md) · [3. Building a Raspberry Pi image →](raspberry-pi.md)
<!-- /book:top -->

How a machine gets its first system. [First run](../README.md#first-run) in
the README gives the one command; this chapter has the rest: installing only
commits you have checked, a Mac, `os-install` and the disk layout it makes,
adding a disk later, enrolling a host with secrets while it installs, and
installing a host that takes its configuration from a registry. It
assumes the overview in [How it works](how-it-works.md); what enrollment is
for is explained in [Secrets](secrets.md).

<!-- book:sections -->
In this chapter:

- [From checked commits](#from-checked-commits)
- [On a Mac](#on-a-mac)
- [Without bootstrap](#without-bootstrap)
- [With os-install](#with-os-install)
- [Adding a disk to a running machine](#adding-a-disk-to-a-running-machine)
- [What the install does](#what-the-install-does)
- [Enrolling during the install](#enrolling-during-the-install)
- [From a registry](#from-a-registry)
<!-- /book:sections -->

## From checked commits

The `bootstrap` command of the README's [First run](../README.md#first-run) takes whatever `main`
has at that moment, which anyone who can push could have changed. To install
only commits whose signatures you have checked, run this on your own machine,
in a checkout of the configuration:

```bash
fleetmgr install prep <hostname>
```

It checks that the checkout's newest commit is signed by a key you trust and
pushed, and so is the fleet-manager commit the installer comes from. The keys
you trust are your own copy of each repository's `fleet/allowed_signers`, kept
by `fleetmgr trust signers` (see
[Signing commits and trusting them](signing-and-trust.md)). Then it prints a line to run on the new machine instead.
That line fetches `bootstrap` by that commit, checks it against a SHA-256
worked out on your machine, and runs it with `REV` and `FLAKE` pinned to those
two commits. Everything after that is fetched with git, by hash. On the
installer ISO, set a password with `passwd` and paste the line over SSH rather
than typing it. When ssh asks about the installer's host key, compare the
fingerprint with the one the installer's own screen shows (`ssh-keygen -lf
/etc/ssh/ssh_host_ed25519_key.pub` there). Something else on the network could
pose as the installer, and would get the disk passphrase you type.

A private host is installed only this way: without the pins, `bootstrap`
stops, unless `UNPINNED=1` is in front of `sh`. A public host is installed
either way, with a warning when it is not pinned.

A host that takes its configuration from a registry (`conf.fleet.delivery.url`;
see
[Hosts that take their configuration from a registry](private-fleet.md#hosts-that-take-their-configuration-from-a-registry))
gets three more words in its line, after its name: the registry's address, the
host's id there, and the SHA-256 of `fleet/allowed_signers` as your copy has
it.

```bash
… sh /tmp/bootstrap desk1 --delivery oci://ghcr.io/example-org/fleet-delivery \
  --delivery-id <id> --signers-sha256 <sha256>
```

Before it prints that line, prep checks that the file in the commit it pins
is your copy, byte for byte, and that the host's manifest, `delivery/<host>`,
is signed by a key you trust, names that commit, and is inside its window.
If not, it says to run `fleetmgr host deliver <host>` first. A host without a
registry address gets the line it always had. The install then goes as in
[From a registry](#from-a-registry) below. To install while the registry is
down, add `--delivery-file <path>` to the line, as in
[From a file](#from-a-file).

## On a Mac

On a Mac, the host is named explicitly the first time, since the machine still
has its default hostname and the switch is what sets it. The accounts listed in
`conf.users.accounts` must already exist, normally created by MDM, since
nix-darwin leaves macOS accounts alone by default. If activation stops with
"Unexpected files in /etc", the Nix installer wrote a file nix-darwin does not
recognise; rename it by adding `.before-nix-darwin` and run the command again.
After the first switch, `sudo darwin-rebuild switch --flake …` is on the PATH.

## Without bootstrap

Without `bootstrap`, from a checkout: on the NixOS ISO,
`nix --extra-experimental-features 'nix-command flakes' run .#os-install`; on a
Mac with Nix installed, `sudo nix run .#darwin-rebuild -- switch --flake .#<hostname>`.

## With os-install

```bash
nix run .#os-install                                   # pick the host and the disk from lists
nix run .#os-install -- -H my-laptop -d /dev/nvme0n1    # or give them as flags
nix run .#os-install -- --help
```

The host's disk layout is generated from `conf.hardware.disk`. `os-install`
only needs to know which host and which physical disk: anything not given as a
flag is chosen from a dropdown (`fzf`, fetched with the app, so nothing has to
be installed first). The disk list leaves out the installer's own boot medium.
It shows what will be erased and asks for the host name as confirmation
(`--yes` skips that), re-running itself with sudo if needed. `-d` takes
`NAME=DEVICE` when a layout declares more than one disk: `main` is
`disk.device`, any other name is a key of `disk.extraDevices`.
`--flake REF` installs from another flake, for example a pinned tag.

```nix
conf.hardware.disk = {
  enable = true;
  device = "/dev/nvme0n1";
  encrypt = true;                                    # the only encryption switch
  volumes.swap.size = "32G";                         # change one field of a default volume
  volumes.data = { size = "500G"; mountpoint = "/data"; };   # a custom volume
  extraDevices.scratch = "/dev/sdb";                 # a further disk joins the volume group
};
```

The layout is always one shape: an LVM volume group `main` over the primary
disk and every `extraDevices` disk, holding the volumes the host declares. With
`encrypt = true` each physical volume is wrapped in a LUKS2 container; with
`false` (a VM, say) it is bare. `encrypt` is the only encryption switch; there
is no second layout. A `fleetmgr` volume (64 MB, mounted at `/var/lib/fleet`, in
the initrd) is always present: it holds the host's secrets identity and
survives a rebuild, or a manual reinstall that keeps it. `os-install` erases
the whole disk, so after an `os-install` the host identity only carries over
with `--identity`. `swap` (16G) and `root` (`100%FREE`, `/`) are
defaults a host changes field by field, or drops with `enable = false`. A host
that needs a layout these options cannot express leaves `disk.enable` off and
writes `hosts/<name>/disko-config.nix` itself, with
`modules/linux/baseline/disk.nix` as the reference.

## Adding a disk to a running machine

It takes two steps, in this order. First,
on the host, `sudo disk-extend <name> <device>` partitions the disk, creates the
LUKS container when the host is encrypted and asks you to choose its
passphrase (use the one the other disks have, so one prompt at boot still
unlocks them all), and joins it to the volume group; `--grow <volume>` also enlarges
that volume and its ext4 or xfs filesystem. It refuses a device that already
carries a filesystem, partition table or LUKS header, and prints the option to
add when it finishes. Second, in the flake, add `extraDevices.<name> =
"<device>"`, commit and switch, so the layout matches the machine and the
initrd unlocks the new container. Declaring the disk before running
`disk-extend` would make the initrd wait for a device that does not exist.

## What the install does

The live ISO keeps its writable store in RAM, so the install is arranged to
keep the system off it. The host's disko script partitions, formats and mounts
the disks at `/mnt`; `os-install` then turns on the swap the layout declares;
and `nixos-install` builds and downloads straight into `/mnt/nix/store`, with
its scratch space on the new disk and anything the ISO already holds copied
rather than downloaded. Only evaluating the configuration uses the installer's
RAM, and with swap on, that can page to the new disk. The system is installed
without a root password — root is locked by the configuration and
administration goes through sudo. A firmware boot entry is written when the
host sets `conf.hardware.boot.efiVariables`. A BIOS host must have the right
device in its layout, since GRUB installs to that one; `os-install` refuses a
different `-d` for it.

On first boot with network, a fleet host (one with `conf.fleet.repo.url`)
clones its configuration into `conf.fleet.localPath` at the revision it was
built from, and keeps retrying until it has a network. The sync starts from
that checkout.

**`/etc/nixos` belongs to the fleet.** Once a machine runs a fleet
configuration, however it got there, the checkout in `conf.fleet.localPath` is
the fleet's. The first-boot clone replaces whatever is there without a
checkout. Every sync leaves the checkout detached at the commit it verified,
holding only the branch it tracks, and, with `resetLocalChanges` on, no local
branches. When the checkout is missing, the sync starts the first-boot clone
again. Keep nothing of your own there.

disko asks for the passphrase while formatting; `os-install` asks once and
gives it to every LUKS container, and at boot one prompt unlocks them all. One
thing stays manual after the first boot, because it cannot happen before the
machine exists, and `os-install` prints it when it applies: enrolling the TPM
as a second unlock method when `conf.hardware.boot.tpm2Unlock` is set
(`systemd-cryptenroll --tpm2-device=auto --tpm2-pcrs=7 <luks device>`, asking
for the passphrase, once per container). Without a TPM chip the passphrase is
simply the only method; the TPM option falls through to it at boot.

## Enrolling during the install

A host with `conf.secrets.repo.url` also needs to be enrolled, which happens
during the install (the full flow is under
[Onboarding a machine](secrets-runbooks.md#onboarding-a-machine) in *Secrets
runbooks*). `os-install` creates the host's identity, prints the enrollment
file's path and its SHA-256, and waits. The SHA-256 is one line, `sha256:` and
64 hex digits in groups of four. For a private flake or a host that takes
deliveries, the identity is made first, in memory, under `/run`, before
`nixos-install`; for any other host it is made after it, under
`/mnt/var/lib/fleet`. Copy the file to the maintainer's machine: on the USB
stick given to `--enroll-out`, or over SSH, with `ssh nixos@<its address> sudo
cat <the path shown> > laptop1.enroll`, since the directory is root's. There,
`fleetmgr secrets host-enroll laptop1 --from laptop1.enroll --enroll-sha256
'<the hash shown>'` checks the file against the hash and admits the host; back
at the installer, pressing Enter fetches the host's secrets and checks that
they decrypt. These flags control the step:

| Flag | Effect |
|---|---|
| `--identity FILE` | Restore a host identity exported by `fleetmgr-identity --export` instead of generating one; no enrollment is needed. A document without a `bundle_key` line, exported before the host had a bundle key, gets a new one, which the host's record does not name: see [Variants](secrets-runbooks.md#variants) |
| `--no-enroll` | Do not wait for enrollment; the host boots with locked accounts and retries the secrets fetch until it is enrolled |
| `--enroll-out PATH` | Also copy the enrollment file to `PATH`, for example a mounted USB stick |
| `--flake git+ssh://…` | A private flake, which the host reads with its own configuration key: the identity is made first, the install waits until its keys are registered, then clones the flake and installs from it. With `?rev=<commit>`, as `fleetmgr install prep` gives it, it installs exactly that commit, and stops if the repository does not have it. See [A private fleet](private-fleet.md) |
| `--delivery URL`, `--delivery-id ID`, `--signers-sha256 HEX` | A host that takes its configuration from a registry: the install takes its file from there, checked against these, instead of the configuration from the forge. It makes no deploy keys. It does not go with `--no-enroll`: the file is made once the host is enrolled. See [From a registry](#from-a-registry) |
| `--delivery-file PATH` | With `--delivery`: take the host's file from `PATH` instead of the registry, checked the same way. See [From a file](#from-a-file) |

What moves where when a host is installed from the stock ISO and enrolled. The
numbers name the flows in the table below the diagram.

```mermaid
flowchart TB
    subgraph maintainer["Maintainer's machine"]
        you["Maintainer"]
        prep(["fleetmgr install prep"])
        enroll(["fleetmgr secrets host-enroll,<br/>user-password"])
    end
    subgraph forge["Forge"]
        secrets[("Secrets repository")]
        config[("Configuration repository")]
    end
    subgraph host["New host"]
        init(["fleetmgr-secrets-sync init"])
        identity[("Identity<br/>/var/lib/fleet")]
        install(["os-install"])
        sync(["Sync"])
        snapshot[("Secrets snapshot")]
        activation(["Activation, sops-nix"])
        decrypted[("/run/secrets")]
    end

    you -- "1 host definition" --> config
    prep -- "1a pinned install line" --> install
    init -- "2 private keys" --> identity
    identity -- "3 enrollment file" --> you
    you -- "4 enrollment file" --> enroll
    enroll -- "5 signed commit" --> secrets
    you -- "6 deploy public keys" --> secrets
    you -- "6 deploy public keys" --> config
    config -- "7 configuration" --> install
    identity -- "8 deploy keys" --> sync
    secrets -- "9 ciphertext" --> sync
    config -- "10 signed commits" --> sync
    sync -- "11 host's files" --> snapshot
    snapshot -- "12 ciphertext" --> activation
    identity -- "13 age key" --> activation
    activation -- "14 secrets" --> decrypted
```

| # | What flows | Where and how |
|---|---|---|
| 1 | The host's definition, in a signed commit | Pushed before the install |
| 1a | The line that runs the install: the configuration commit and the fleet-manager commit the installer comes from, and `bootstrap`'s SHA-256 | `fleetmgr install prep HOST` checks both commits' signatures; the line is pasted on the installer |
| 2 | Its age key and bundle key, and, for a host that fetches from the forge, its secrets deploy key and configuration deploy key | Made on the host; the private halves never leave it |
| 3 | The enrollment file: the age recipient, the bundle recipient and the deploy public keys the host has | Its SHA-256 is shown on the installer's screen; the file is copied to a USB stick with `--enroll-out`, or over SSH |
| 4 | The enrollment file, and its SHA-256 read off the installer's screen | `fleetmgr secrets host-enroll HOST --from FILE --enroll-sha256 HASH`, which refuses a file that does not match |
| 5 | Signed commits on the host's own branch, `host/HOST`, one per command: its enrollment record, support's keys, and the host's and its accounts' files, encrypted to the host and the recovery key | `host-enroll`, `user-keys support`, then `user-password` for each account, then `git push origin host/HOST` |
| 6 | Deploy public keys, registered read-only | The secrets deploy key on the secrets repository; the configuration deploy key on the configuration repository, for a private one only |
| 7 | The host's configuration, at the pinned commit | Cloned with the configuration deploy key when private; a repository without that commit stops the install |
| 8 | The secrets deploy key, and the configuration deploy key when private | Each fetch uses its own key and offers no other |
| 9 | The secrets, as ciphertext, in a signed commit | Verified, never older than the last one accepted, and only this host's files are kept |
| 10 | Configuration commits, signed | Verified and never older; the host rebuilds from them |
| 11 | This host's files | The snapshot in `/var/lib/fleet/secrets` |
| 12 | The ciphertext | Read at activation |
| 13 | The age key | Decrypts it |
| 14 | Passwords, keys and other secrets | In `/run/secrets`, with the owner and mode each secret declares |

Steps 6 to 8 are for a host that fetches from the forge, which `fleetmgr host
new` sets up only with `--forge`: without it the host takes deliveries, from
the fleet's registry, `deliveryUrl` in the inventory's `lib.mkFleet`. If that
sets none and you name no registry with `--delivery`, `host new` stops before
it changes anything. `os-install` has
`fleetmgr-secrets-sync init` make the deploy keys, with `--deploy-keys`, only
for a host that is not installed with `--delivery`. A host that takes
deliveries has none, and there is nothing to register for it.

The order depends on the configuration. A public one is installed first:
`init` makes the identity on the new disk after `nixos-install`, and the
installer waits while the host is enrolled, then fetches its secrets before
the first boot. A private one can't be read until the host is enrolled, so
`init` makes the identity first, in memory, the installer waits for both
deploy keys to be registered, then clones the configuration, installs, and
writes the identity onto the new disk.

The flake check `fleet-install` runs the private case from start to end in
VMs: a host set up by `fleetmgr host new --forge`, installed by `os-install`
on an encrypted disk while it is enrolled, then booted from that disk. It checks the
first-boot clone, the secrets, support's login, `fleetmgr host check` and the
sync. Run it with `nix build .#checks.x86_64-linux.fleet-install`.

## From a registry

A host with a `conf.fleet.delivery.id` takes its configuration and secrets
from a registry, its own `conf.fleet.delivery.url` or else the fleet's
`deliveryUrl`, and `fleetmgr host new` sets a host up this way unless you give
`--forge`. It is one file encrypted to the host (see
[A host that takes deliveries](how-it-works.md#a-host-that-takes-deliveries)
in *How it works*). It is installed from that file too, never from the forge,
with the line `fleetmgr install prep` prints for it. The installer has nothing
of its own to check a file from a registry with, so the line pins what it
checks with: the configuration commit, as for any host, and the SHA-256 of
the signers file in that commit.

1. `os-install` makes the host's identity, in memory, and shows the
   enrollment file's SHA-256, as for a private flake.
2. On your machine, `fleetmgr host new <host> --from <the file>
   --enroll-sha256 '<the hash shown>'`, with the flags the host was set up
   with (and `--delivery <oci address>` if part one named a registry other
   than the fleet's), enrolls the host and runs `fleetmgr host deliver` for
   it. The host
   has no deploy keys, so there is none to register: each register step says
   so. By hand, that is `fleetmgr secrets host-enroll` with the same
   `--from` and `--enroll-sha256`, pushing `host/<host>`, and
   `fleetmgr host deliver <host>`.
3. The installer asks the registry for the host's file, as the host does: a
   unit of its own, which runs as a user that exists only while it runs,
   downloads and decrypts it, and git reads it once. Until there is a file
   that the host's bundle key opens, it waits: on a terminal, Enter tries again.
4. Then, as root and before anything is erased, it checks the file:
   - every object, through git's checks;
   - the configuration in it is the commit the line pins. For an older one
     the installer waits, and says to run `fleetmgr host deliver`; a newer one
     stops the install, and says to run `fleetmgr install prep` again;
   - `fleet/allowed_signers` in that commit has the SHA-256 the line names,
     and a key in it signed the commit;
   - the registry address and the id the host's configuration names are the line's;
   - the manifest, as the host checks it: signed with that file, for this
     host and its id, inside its window, naming exactly the commits the
     file holds.
5. It installs from that commit. Then it fills the host's two mirrors on the
   new disk, takes the secrets from them, and writes every record the host's
   first sync compares with: the configuration's (`accepted`, and
   `accepted.url`, which keeps `conf.fleet.repo.url`), the secrets' and each
   user's, and the delivery's own (`/var/lib/fleet-sync/delivery/last`). If
   the secrets do not decrypt yet, it writes none of them.
6. At the first boot the first-boot clone takes the host's delivery as each
   sync does: the clock, the registry, the checks, the mirrors, the secrets from
   one, and `/etc/nixos` cloned from the other at the commit the system was
   built from. It takes nothing else; with the records written at the
   install, the registry's answer is that nothing is newer.

The host has no deploy keys: `os-install --delivery` says `It has no deploy
keys: it takes its configuration and secrets from its file only.` The flake
check `fleet-install-delivery` runs this from start
to end, against a real registry on the forge VM, through to a second
delivery reaching the host. Run it with
`nix build .#checks.x86_64-linux.fleet-install-delivery`.

### From a file

When the registry is down, the installer can take the host's file from a path
instead: a USB stick, or a file copied to the installer over SSH. Add
`--delivery-file <path>` to the line `fleetmgr install prep` printed, for
example `--delivery-file /media/stick/<id>.age`. The path need not be there
yet, since the file can only be made once the host is enrolled.

1. `os-install` makes the host's identity and shows the enrollment file's
   SHA-256, as above, and waits, saying `there is no file at <path> yet`.
2. On your machine, enroll the host as in step 2 above. `host new` ends with a
   delivery through the registry, which fails while the registry is down; it
   says so after it has pushed everything, the host's manifest included.
3. `fleetmgr host deliver <host> --protocol file --out <dir> --flake inventory
   --repo secrets` writes the host's file as `<dir>/<id>.age`, readable by you
   alone. It is the file the registry would hold, encrypted to the host's
   bundle key.
4. Put it at the path on the installer, and press Enter. The installer opens
   it as root and hands it to the same kind of unit as a download, with no
   network. Every check in step 4 above is the same; a file that fails one is
   refused, and the installer waits for another.
5. The install and the records go as above. The delivery's record has the
   file's own SHA-256, no version, and `source=local`.
6. At the first boot the host asks the registry as each sync does. If the
   registry still cannot be reached, it goes on with the delivery the
   installer took. Once the registry is back, the host takes its file there,
   which holds the same manifest, at its next sync.

The flake check `fleet-install-delivery-file` runs this from start to end, with
the registry down for the first boot. Run it with
`nix build .#checks.x86_64-linux.fleet-install-delivery-file`.

<!-- book:bottom -->
---

[← 1. How it works](how-it-works.md) · [Contents](README.md) · [3. Building a Raspberry Pi image →](raspberry-pi.md)
<!-- /book:bottom -->
