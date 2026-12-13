# The revision every host in the VM tests is built from: a constant, in place
# of the flake's commit (conf.fleet.revision), so that a commit that changes
# nothing a test builds leaves the test as it was and its result comes from
# the cache. It has a commit's shape and is in none of the tests' repositories,
# as a real commit of this repository would be.
{
  conf.fleet.revision = "0000000000000000000000000000000000000000";
}
