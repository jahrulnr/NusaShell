package ssh

import (
	"strings"
	"testing"
)

// Every fixed script a Windows target is sent travels as one
// -EncodedCommand argument; the exec channel's command limit is the
// reason the scripts stay small.
func TestEncodedCommandsFit(t *testing.T) {
	for name, script := range map[string]string{
		"wrapper": windowsWrapper,
	} {
		for _, psShell := range []bool{false, true} {
			c := &Conn{psShell: psShell}
			line := c.remoteLine(powershellEncoded(script) + " 2>&1")
			if len(line) >= 8000 {
				t.Errorf("%s (psShell=%v) exec line is %d chars", name, psShell, len(line))
			}
			// base64 carries no quote, so the wrap's own pair is the only
			// quoting the line has.
			if n := strings.Count(line, "'"); n != map[bool]int{false: 0, true: 2}[psShell] {
				t.Errorf("%s (psShell=%v) has %d quotes", name, psShell, n)
			}
		}
	}
	// Output's line carries no merge redirect: stderr stays its own stream.
	c := &Conn{}
	if line := c.remoteLine(powershellEncoded("echo hi")); strings.Contains(line, "2>&1") {
		t.Errorf("Output line merged streams: %s", line)
	}
	if line := (&Conn{psShell: true}).remoteLine(powershellEncoded("echo hi")); !strings.HasPrefix(line, "cmd /c '") || !strings.HasSuffix(line, "'; exit $LASTEXITCODE") {
		t.Errorf("psShell wrap = %s", line)
	}
}

func TestUTF16LE(t *testing.T) {
	b := utf16LE("Aé")
	if len(b) != 4 || b[0] != 'A' || b[2] != 0xE9 || b[3] != 0 {
		t.Errorf("utf16LE(Aé) = % x", b)
	}
}
