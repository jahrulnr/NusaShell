package system

import (
	"errors"
	"strings"
	"testing"
)

// Display names the command a person would type: sudo in front when this
// host has it, doas when sudo is absent, nothing as root or in a container.
func TestElevatedDisplayPrefix(t *testing.T) {
	for _, tc := range []struct {
		name string
		e    Elevated
		want string
	}{
		{"root", Elevated{Root: true, Sudo: "/usr/bin/sudo", Doas: "/usr/bin/doas"}, "rc-service nusashell start"},
		{"container", Elevated{Container: true, Sudo: "/usr/bin/sudo", Doas: "/usr/bin/doas"}, "rc-service nusashell start"},
		{"sudo wins over doas", Elevated{Sudo: "/usr/bin/sudo", Doas: "/usr/bin/doas"}, "sudo rc-service nusashell start"},
		{"doas without sudo", Elevated{Doas: "/usr/bin/doas"}, "doas rc-service nusashell start"},
		{"neither installed", Elevated{}, "rc-service nusashell start"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.e.Display("rc-service", "nusashell", "start"); got != tc.want {
				t.Fatalf("Display = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestHostElevatedFindsDoas(t *testing.T) {
	e := HostElevated(func(name string) (string, error) {
		if name == "doas" {
			return "/usr/bin/doas", nil
		}
		return "", errors.New("not found")
	}, nil)
	if e.Doas != "/usr/bin/doas" {
		t.Fatalf("Doas = %q, want the looked-up path", e.Doas)
	}
	if e.Sudo != "" {
		t.Fatalf("Sudo = %q, want empty when sudo is not installed", e.Sudo)
	}
}

// PlanCommands makes one decision for a mixed set of steps: root runs them
// as they are, password-free sudo runs them through sudo, anything else
// leaves the running to a person and answers the commands they type.
func TestPlanCommandsOneDecision(t *testing.T) {
	cmds := []Command{
		{Name: "rc-service", Args: []string{"nusashell", "stop"}, Argv: []string{"/sbin/rc-service", "nusashell", "stop"}},
		{Name: "rm", Args: []string{"/etc/init.d/nusashell"}, Argv: []string{"/bin/rm", "/etc/init.d/nusashell"}},
	}
	steps, commands := Elevated{Root: true}.PlanCommands(cmds)
	if len(steps) != 2 || steps[0][0] != "/sbin/rc-service" || steps[1][0] != "/bin/rm" {
		t.Fatalf("root steps = %q", steps)
	}
	if strings.Join(commands, "|") != "rc-service nusashell stop|rm /etc/init.d/nusashell" {
		t.Fatalf("root commands = %q", commands)
	}
	if steps, commands := (Elevated{AllowSudo: func([][]string) bool { return false }}).PlanCommands(cmds); steps != nil || len(commands) != 2 {
		t.Fatalf("no-root plan = %q, %q; want nil steps and the commands", steps, commands)
	}
	var asked [][]string
	sudo := Elevated{Sudo: "/usr/bin/sudo", AllowSudo: func(steps [][]string) bool {
		asked = steps
		return len(steps) == 2
	}}
	steps, _ = sudo.PlanCommands(cmds)
	if len(steps) != 2 || strings.Join(steps[0], " ") != "/usr/bin/sudo -n -k -- /sbin/rc-service nusashell stop" {
		t.Fatalf("sudo steps = %q", steps)
	}
	if len(asked) != 2 {
		t.Fatalf("AllowSudo asked about %d steps, want both in one decision", len(asked))
	}
	if _, commands := sudo.PlanCommands(cmds); strings.Contains(commands[0], "sudo") == false {
		t.Fatalf("commands = %q, want the sudo prefix shown", commands)
	}
}
