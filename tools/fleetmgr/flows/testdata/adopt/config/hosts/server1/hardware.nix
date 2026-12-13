# server1's boot loader, as the machine had it.
{ ... }:
{
  boot.loader.grub.device = "/dev/disk/by-id/ata-QEMU_HARDDISK_QM00001";
}
