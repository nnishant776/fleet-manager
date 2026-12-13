# Stamps every home generation with the flake revision it was built from, so
# the system can tell a self-managed home that has fallen behind (or is built
# from something else entirely) from one that is current. The revision is the
# system's (conf.fleet.revision), and the flake's for a home built on its own.
{
  inputs,
  osConfig ? null,
  ...
}:
{
  xdg.configFile."org/revision".text =
    osConfig.conf.fleet.revision or inputs.self.rev or inputs.self.dirtyRev or "unknown";
}
