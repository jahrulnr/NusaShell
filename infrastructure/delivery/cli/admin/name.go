package admin

// CLIName is the installed binary / argv[0] basename for help and errors.
const CLIName = "nusashell"

// ProductName is the human-facing product label in banners and titles.
const ProductName = "NusaShell"

// EnvManaged marks a serve process the host service manager launched:
// its generated-password line stays on stderr, where journals still
// capture it, instead of stdout a launcher may discard.
const EnvManaged = "NUSASHELL_MANAGED"
