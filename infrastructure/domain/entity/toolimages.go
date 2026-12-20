package entity

import (
	"strconv"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// ToolImagesOnWire is how many of the newest tool-output images one model
// request carries. Older tool-output images travel as a one-line note
// naming where they were saved, so a long screen or browser session does
// not resend every screenshot on every request.
const ToolImagesOnWire = 2

// ToolImageKey names one tool-output attachment within a history:
// the tool call id and the attachment's index in that call's outputs.
func ToolImageKey(callID string, index int) string {
	return callID + "#" + strconv.Itoa(index)
}

// NewestToolImages answers the keys of the ToolImagesOnWire newest
// image attachments among the tool outputs in history, newest last in
// history order. Attachments of other modalities are not counted.
func NewestToolImages(history []Message) map[string]bool {
	keep := make(map[string]bool, ToolImagesOnWire)
	for i := len(history) - 1; i >= 0 && len(keep) < ToolImagesOnWire; i-- {
		calls := history[i].ToolCalls()
		for j := len(calls) - 1; j >= 0 && len(keep) < ToolImagesOnWire; j-- {
			atts := calls[j].OutputAttachments()
			for k := len(atts) - 1; k >= 0 && len(keep) < ToolImagesOnWire; k-- {
				if atts[k].Modality() == enum.ModalityImage {
					keep[ToolImageKey(calls[j].ID(), k)] = true
				}
			}
		}
	}
	return keep
}
