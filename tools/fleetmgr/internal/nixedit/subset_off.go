//go:build !(grammar_subset && grammar_subset_nix)

package nixedit

// subsetBuild: built with every grammar gotreesitter ships embedded, some of
// them copyleft. TestSubsetBuild fails; build with
// -tags grammar_subset,grammar_subset_nix (GOFLAGS in CI, tags in package.nix).
const subsetBuild = false
