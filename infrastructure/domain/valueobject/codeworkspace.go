package valueobject

// WorkspaceProject is the NusaShell-owned part of a .code-workspace
// document. Every scalar is a pointer because absence in the file is not
// the same value as false or empty.
type WorkspaceProject struct {
	Name                 *string
	Instructions         *string
	Pinned               *bool
	MemoryGlobalEnabled  *bool
	MemoryProjectEnabled *bool
	LocalModelsOnly      *bool
}

// WorkspaceFolder is one usable local folder entry: Original is the
// spelling the file carried, Path the absolute form it resolved to.
type WorkspaceFolder struct {
	Original string
	Path     string
}

// CodeWorkspace is the local workspace document's folders plus the
// NusaShell project fields it carries.
type CodeWorkspace struct {
	Folders []WorkspaceFolder
	Project WorkspaceProject
}
