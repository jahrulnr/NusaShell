package system

import (
	"bytes"
	"encoding/xml"
	"io"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// winEvent is one <Event> of wevtutil /f:xml output — the Windows Event Log
// shape; only the Windows adapters decode it today, but the file stays
// untagged so its parsing and classification are testable everywhere.
type winEvent struct {
	System struct {
		Provider struct {
			Name string `xml:"Name,attr"`
		} `xml:"Provider"`
		EventID     int `xml:"EventID"`
		TimeCreated struct {
			SystemTime string `xml:"SystemTime,attr"`
		} `xml:"TimeCreated"`
		RecordID string `xml:"EventRecordID"`
		Channel  string `xml:"Channel"`
	} `xml:"System"`
	Data []struct {
		Name  string `xml:"Name,attr"`
		Value string `xml:",chardata"`
	} `xml:"EventData>Data"`
}

func (e winEvent) data(name string, index int) string {
	for _, d := range e.Data {
		if d.Name == name {
			return strings.TrimSpace(d.Value)
		}
	}
	if index >= 0 && index < len(e.Data) {
		return strings.TrimSpace(e.Data[index].Value)
	}
	return ""
}

// decodeEventLog reads wevtutil /f:xml output: a stream of <Event> elements
// with no single root, wrapped here for the decoder.
func decodeEventLog(out []byte) ([]winEvent, error) {
	dec := xml.NewDecoder(io.MultiReader(strings.NewReader("<Events>"), bytes.NewReader(out), strings.NewReader("</Events>")))
	var all struct {
		Events []winEvent `xml:"Event"`
	}
	if err := dec.Decode(&all); err != nil {
		return nil, err
	}
	return all.Events, nil
}

// shutdownEnding classifies the System-log records of one boot boundary:
// 6006 (the event log service stopped) and 1074 (a process initiated the
// shutdown) are planned stops; 41 (Kernel-Power) and 6008 (unexpected
// shutdown) are not. The two never legitimately coexist — when they do, the
// unsafe answer wins.
func shutdownEnding(events []winEvent, since, until time.Time) dservice.ShutdownEnding {
	planned, unexpected := false, false
	for _, e := range events {
		at, err := time.Parse(time.RFC3339Nano, e.System.TimeCreated.SystemTime)
		if err != nil || !at.After(since) || at.After(until) {
			continue
		}
		switch e.System.EventID {
		case 6006, 1074:
			planned = true
		case 41, 6008:
			unexpected = true
		}
	}
	switch {
	case unexpected:
		return dservice.ShutdownUnexpected
	case planned:
		return dservice.ShutdownPlanned
	}
	return dservice.ShutdownUnknown
}
