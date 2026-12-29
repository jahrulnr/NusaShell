package system

// CmdArgs is the argument string that runs command through cmd.exe
// (ADR-0019 §3): /S strips only the outer quotes, so the command's own
// quoting reaches cmd verbatim. Every caller that shells out to cmd —
// this host's exec and a Windows SSH machine's wrapper — uses this one
// rule.
func CmdArgs(command string) string {
	return `/S /C "` + command + `"`
}
