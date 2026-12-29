package service

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// WorkloadBlockError's text is what a model relays: the sentence, plus
// where the administrator commands are when there are any, or the note
// when the diagnosis is a fix on someone else's side, else the sentence
// alone.
func TestWorkloadBlockErrorText(t *testing.T) {
	t.Run("commands", func(t *testing.T) {
		err := &WorkloadBlockError{Block: WorkloadBlock{
			Code:     WorkloadBlockCPUNotDelegated,
			Message:  "systemd does not let x's services limit CPU use, so NusaShell will not start local commands.",
			Commands: []string{"sudo systemctl restart user@1000.service"},
			Note:     "The last command restarts the unit.",
		}}
		want := "systemd does not let x's services limit CPU use, so NusaShell will not start local commands. An administrator can fix this; the Terminal tab shows the commands."
		if got := err.Error(); got != want {
			t.Fatalf("with commands = %q, want %q", got, want)
		}
	})
	t.Run("a note", func(t *testing.T) {
		err := &WorkloadBlockError{Block: WorkloadBlock{
			Code:    WorkloadBlockContainerCgroup,
			Message: "This container does not let NusaShell limit what local commands use, so NusaShell will not start them. Files, chat, and hosted models still work.",
			Note:    "To allow it, run NusaShell as root in the container.",
		}}
		want := "This container does not let NusaShell limit what local commands use, so NusaShell will not start them. Files, chat, and hosted models still work. To allow it, run NusaShell as root in the container."
		if got := err.Error(); got != want {
			t.Fatalf("with a note = %q, want %q", got, want)
		}
	})
	t.Run("the sentence alone", func(t *testing.T) {
		err := &WorkloadBlockError{Block: WorkloadBlock{Code: WorkloadBlockNoUserManager, Message: "no manager."}}
		if got := err.Error(); got != "no manager." {
			t.Fatalf("alone = %q, want the sentence", got)
		}
	})
}

// The refusal keeps its cause for the log line, never for the API body,
// and stays an ErrWorkloadUnavailable for every existing check.
func TestWorkloadBlockErrorCarriesCause(t *testing.T) {
	cause := errors.New("cgroup.procs is not writable: permission denied")
	err := &WorkloadBlockError{
		Block: WorkloadBlock{Code: WorkloadBlockContainerCgroup, Message: "no."},
		Cause: cause,
	}
	if !errors.Is(err, ErrWorkloadUnavailable) {
		t.Fatal("the block error must unwrap to ErrWorkloadUnavailable")
	}
	block := BlockedBy(err)
	if block == nil || block.Code != WorkloadBlockContainerCgroup {
		t.Fatalf("BlockedBy = %+v", block)
	}
	if string(WorkloadBlockContainerCgroup) != "container_cgroup" {
		t.Fatalf("container code = %q, want container_cgroup", WorkloadBlockContainerCgroup)
	}
	raw, mErr := json.Marshal(err)
	if mErr != nil {
		t.Fatalf("marshal: %v", mErr)
	}
	if strings.Contains(string(raw), "cause") || strings.Contains(string(raw), "permission denied") {
		t.Fatalf("the cause must never reach the API body: %s", raw)
	}
	if !strings.Contains(string(raw), "container_cgroup") {
		t.Fatalf("the diagnosis must reach the API body: %s", raw)
	}
}
