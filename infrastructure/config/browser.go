package config

// BrowserConfig configures the threads' browser.
type BrowserConfig struct {
	// Exec is the Chrome or Chromium binary; empty finds one on the host.
	Exec string `json:"exec"`
	// Dir holds one profile folder per named profile, each keeping its
	// cookies, storage, and history across restarts. Empty keeps them
	// under `<storage.dir>/browser`.
	//
	// A browser profile cannot live on a filesystem that refuses symlinks:
	// Chrome keeps its process-singleton lock as one, and aborts the launch
	// when it cannot create it. An NTFS mount without the `symlinks` option
	// is such a filesystem. Left empty, the folder moves to the user's config
	// directory (`nusashell/browser`) when the data folder is on one; a folder
	// set here is used as given, and a launch there fails with advice.
	Dir string `json:"dir"`
	// ShowAgentPages is whether NusaShell opens the local pages a thread's
	// agent starts in the thread's browser tab by itself. A pointer so an
	// explicit false survives normalization — the default is on.
	ShowAgentPages *bool `json:"showAgentPages"`
}

// AgentPages reports whether agent-started local pages open in the
// thread's browser tab; unset means on.
func (c BrowserConfig) AgentPages() bool {
	return c.ShowAgentPages == nil || *c.ShowAgentPages
}

func (c *BrowserConfig) Normalize() {
	ApplyDefaults(c)
	if c.ShowAgentPages == nil {
		on := true
		c.ShowAgentPages = &on
	}
}
