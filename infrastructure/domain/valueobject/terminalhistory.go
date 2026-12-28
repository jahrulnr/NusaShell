package valueobject

// TerminalHistory is where one project's terminals keep the commands the
// owner types: apart from every other project's, and from the shell's own.
type TerminalHistory struct {
	// Key names the history: letters, digits and underscores only.
	Key string
	// Dir is the folder that holds the history, one file per shell.
	Dir string
	// Integration is the folder with the startup files that point a shell
	// at its history.
	Integration string
}
