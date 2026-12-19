# Test of the rpi-image card's first boot on x86_64. The node has the image's
# network-relevant layers, from the same nixpkgs as the image: NixOS's
# installation-device profile (which brings NetworkManager), the nixos-images
# installer (systemd-networkd, iwd) and lib/apps/rpi-image/firstboot.nix. The
# Pi board support and nixos-raspberrypi's installer module are left out.
# A FAT disk labelled FIRMWARE carries firstboot/ files written as on Windows
# (CRLF; the key file with a byte-order mark and no final newline), with an
# SSID that has a space and a passphrase with quotes, a backslash, a dollar
# and a hash. A router on a second simulated radio, in its
# own network namespace, offers WPA2/WPA3 and DHCP (tests/lib/hwsim-router.nix).
# The test checks that the first boot sets the hostname, installs the SSH key
# and adds the network to /etc/wpa_supplicant/imperative.conf, which a host on
# the networkd backend reads after the switch; and that the card then joins
# the Wi-Fi with systemd-networkd and wpa_supplicant alone and gets IPv4.
# Run it with `nix build .#checks.x86_64-linux.rpi-image-firstboot`.
{ inputs }:
let
  # The image's nixpkgs, not this flake's, so the wpa_supplicant, networkd and
  # hostnamed modules are the ones on the card.
  pkgs = inputs.nixos-raspberrypi.inputs.nixpkgs.legacyPackages.x86_64-linux;
  nixos-images = inputs.nixos-raspberrypi.inputs.nixos-images;

  ssid = "home net";
  psk = ''say "hi" \ $5 #1'';
  hostName = "pi-test";

  # On 5 GHz channel 149 (5745 MHz), as many home routers in India use.
  router = import ../lib/hwsim-router.nix { inherit pkgs; } {
    inherit ssid;
    passphrase = psk;
    hwMode = "a";
    channel = 149;
  };

  # What a card owner would generate on their workstation.
  sshKey = pkgs.runCommand "rpi-firstboot-key" { nativeBuildInputs = [ pkgs.openssh ]; } ''
    mkdir $out
    ssh-keygen -q -t ed25519 -N "" -C owner -f $out/id_ed25519
  '';

  firmware =
    pkgs.runCommand "rpi-firstboot-firmware.img"
      {
        nativeBuildInputs = [
          pkgs.dosfstools
          pkgs.mtools
        ];
      }
      ''
        mkdir firstboot
        printf '%s\r\n' ${hostName} > firstboot/hostname
        # As Windows Notepad may save it: a byte-order mark and no final newline.
        printf '\xef\xbb\xbf%s' "$(cat ${sshKey}/id_ed25519.pub)" > firstboot/authorized_keys
        printf 'SSID=%s\r\nPSK=%s\r\nCOUNTRY=in\r\n' '${ssid}' '${psk}' > firstboot/wifi
        mkfs.vfat -C -n FIRMWARE $out 8192
        mcopy -s -i $out firstboot ::firstboot
      '';
in
pkgs.testers.runNixOSTest {
  name = "rpi-image-firstboot";

  # The installation-device profile adds a nixpkgs overlay.
  node.pkgsReadOnly = false;

  nodes.machine = { lib, modulesPath, ... }: {
    imports = [
      (modulesPath + "/profiles/installation-device.nix")
      "${nixos-images}/nix/image-installer/module.nix"
      ../../lib/apps/rpi-image/firstboot.nix
    ];

    # The VM module turns Wi-Fi off in every test VM (mkVMOverride, priority
    # 10); this one has radios, so restore what firstboot.nix sets on the card.
    # That firstboot.nix wins over nixos-raspberrypi's own mkForce false is
    # checked on the real image by rpi-image-config.
    networking.wireless.enable = lib.mkOverride 9 true;

    # The image logs root in on the console and runs a status screen that
    # redraws every two seconds; on the test's serial console that only floods
    # the log.
    services.getty.autologinUser = lib.mkOverride 10 null;

    # The card's FAT partition, mounted as the image mounts it.
    virtualisation.qemu.drives = [
      {
        name = "firmware";
        file = "${firmware}";
        driveExtraOpts = {
          format = "raw";
          snapshot = "on";
        };
      }
    ];
    virtualisation.fileSystems."/boot/firmware" = {
      device = "/dev/disk/by-label/FIRMWARE";
      fsType = "vfat";
      options = [
        "noatime"
        "noauto"
        "x-systemd.automount"
        "x-systemd.idle-timeout=1min"
      ];
    };

    # Two simulated radios: wlan0 becomes the router, wlan1 is the Pi's Wi-Fi.
    boot.kernelModules = [ "mac80211_hwsim" ];
    environment.systemPackages = [ router ];
  };

  testScript = ''
    machine.start()
    machine.wait_for_unit("rpi-firstboot.service")

    with subtest("the first boot applied the card's settings"):
        machine.succeed("test -e /var/lib/rpi-firstboot.done")
        machine.succeed('test "$(cat /etc/hostname)" = ${hostName}')
        machine.succeed('test "$(hostnamectl --static)" = ${hostName}')
        for home in ["/root", "/home/nixos"]:
            machine.succeed(f"diff {home}/.ssh/authorized_keys ${sshKey}/id_ed25519.pub")
        # The Wi-Fi passphrase does not stay on the card.
        machine.fail("test -e /boot/firmware/firstboot/wifi")
        # The network is in the file a networkd host reads after the switch,
        # readable by wpa_supplicant only.
        machine.succeed("grep -q 'ssid=686f6d65206e6574' /etc/wpa_supplicant/imperative.conf")
        # The card's lower-case country, first in the file.
        machine.succeed('test "$(head -1 /etc/wpa_supplicant/imperative.conf)" = country=IN')
        machine.succeed('test "$(stat -c %a /etc/wpa_supplicant)" = 750')
        machine.fail("runuser -u nobody -- cat /etc/wpa_supplicant/imperative.conf")
        machine.wait_for_unit("wpa_supplicant.service")
        machine.succeed('test "$(stat -c %a /etc/wpa_supplicant/imperative.conf)" = 660')

    with subtest("systemd-networkd and wpa_supplicant alone manage the network"):
        machine.fail("systemctl cat NetworkManager.service")
        machine.fail("systemctl is-active iwd.service")
        machine.succeed("systemctl is-active systemd-networkd.service")
        machine.succeed("systemctl is-active wpa_supplicant.service")

    with subtest("joins the Wi-Fi and gets IPv4 by DHCP"):
        machine.succeed("hwsim-router")
        machine.wait_until_succeeds("ip -4 -br addr show wlan1 | grep -q 192.168.77.", timeout=120)
        machine.succeed("ping -c1 -W2 192.168.77.1")
        # On the router's 5 GHz channel, under the card's country.
        machine.succeed("wpa_cli -i wlan1 status | grep -qx freq=5745")
        machine.succeed('test "$(wpa_cli -i wlan1 get country)" = IN')
        machine.succeed("resolvectl status wlan1 | grep -q '+mDNS'")

    with subtest("the owner's key logs in as nixos on the Wi-Fi address"):
        ip = machine.succeed(
            "ip -4 -o addr show wlan1 | awk '{print $4}' | cut -d/ -f1"
        ).strip()
        machine.succeed("install -m 600 ${sshKey}/id_ed25519 /tmp/key")
        # Each try is bounded, and tried again for up to two minutes: on a
        # busy runner sshd can be slow to answer the first connection over the
        # new Wi-Fi link, and a try that stalls would otherwise hang the test.
        machine.wait_until_succeeds(
            "timeout 30 ssh -i /tmp/key -o BatchMode=yes -o StrictHostKeyChecking=no"
            " -o ConnectTimeout=10 -o ServerAliveInterval=5 -o ServerAliveCountMax=2"
            f" nixos@{ip} true",
            timeout=120,
        )
  '';
}
