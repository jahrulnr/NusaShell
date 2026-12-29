package system

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
)

// Elevated answers how one set of administrator steps runs on this host:
// as root NusaShell runs them as they are; a regular user gets sudo in
// front, but only when sudo is installed and allows each exact step
// without a password — otherwise NusaShell does not run them at all and
// shows the commands for a person to run. Inside a container a non-root
// user is handed the steps as they are: there the package manager is often
// the container's own root, and a password prompt cannot be answered.
type Elevated struct {
	// Root is true when this process runs as root.
	Root bool
	// Container is true inside a container.
	Container bool
	// Sudo is sudo's path; "" when sudo is not installed. Its absence is
	// also what keeps a "sudo " prefix off the displayed commands.
	Sudo string
	// Doas is doas's path; "" when doas is not installed. It only changes
	// Display: the prefix "doas " shows when this host is not root, not in
	// a container and has no sudo. Plan never runs doas.
	Doas string
	// AllowSudo reports whether password-free sudo permits the exact
	// steps — sudo -n -k -- /bin/true and sudo -n -k -l -- <step> for each.
	AllowSudo func(steps [][]string) bool
}

// HostElevated reads this host's facts for Elevated: root from the real
// uid, a container from InContainer, sudo from lookup (system.LookPath in
// production). allowSudo is SudoAllows over a probe context; nil answers
// no, so a host without the check never runs steps through sudo.
func HostElevated(lookup func(string) (string, error), allowSudo func(sudo string, steps [][]string) bool) Elevated {
	e := Elevated{Root: os.Geteuid() == 0, Container: InContainer()}
	if p, err := lookup("sudo"); err == nil {
		e.Sudo = p
	}
	if p, err := lookup("doas"); err == nil {
		e.Doas = p
	}
	if e.Sudo != "" && allowSudo != nil {
		sudo := e.Sudo
		e.AllowSudo = func(steps [][]string) bool { return allowSudo(sudo, steps) }
	}
	return e
}

// SudoAllows runs the password-free sudo check for steps: sudo -n -k --
// /bin/true must succeed, then sudo -n -k -l -- <step> for each exact step
// — being allowed to run one program is not being allowed to run this one.
// probe bounds every call.
func SudoAllows(probe context.Context, sudo string, steps [][]string) bool {
	if err := exec.CommandContext(probe, sudo, "-n", "-k", "--", "/bin/true").Run(); err != nil {
		return false
	}
	for _, step := range steps {
		args := slices.Concat([]string{"-n", "-k", "-l", "--"}, step)
		if err := exec.CommandContext(probe, sudo, args...).Run(); err != nil {
			return false
		}
	}
	return true
}

// Display answers the command a person would type for one step: name and
// args, with sudo in front when this host is neither root nor a container
// and sudo is installed — else doas, when that is what the host has.
func (e Elevated) Display(name string, args ...string) string {
	cmd := strings.TrimSpace(name + " " + strings.Join(args, " "))
	if e.Root || e.Container {
		return cmd
	}
	if e.Sudo != "" {
		return "sudo " + cmd
	}
	if e.Doas != "" {
		return "doas " + cmd
	}
	return cmd
}

// Command is one administrator command: the name and arguments a person
// types, beside the argv that runs it on this host — argv[0] the tool's
// resolved path, argv[1:] its arguments.
type Command struct {
	Name string
	Args []string
	Argv []string
}

// Plan answers how one package manager's steps run on this host: the argv
// steps to execute — nil when NusaShell cannot run them, so the caller
// shows the commands instead — and the commands a person would type.
// bin is the manager's resolved path, name what a person types, args each
// step's arguments.
func (e Elevated) Plan(bin, name string, args [][]string) (steps [][]string, commands []string) {
	cmds := make([]Command, 0, len(args))
	for _, a := range args {
		cmds = append(cmds, Command{Name: name, Args: a, Argv: slices.Concat([]string{bin}, a)})
	}
	return e.PlanCommands(cmds)
}

// PlanCommands answers how a set of administrator commands runs on this
// host: the argv steps to execute — nil when NusaShell cannot run them, so
// the caller shows the commands instead — and the commands a person would
// type. One decision covers every command: either NusaShell runs them all
// or the person runs them.
func (e Elevated) PlanCommands(cmds []Command) (steps [][]string, commands []string) {
	steps = make([][]string, 0, len(cmds))
	for _, c := range cmds {
		steps = append(steps, c.Argv)
		commands = append(commands, e.Display(c.Name, c.Args...))
	}
	if e.Root {
		return steps, commands
	}
	if e.Sudo != "" && e.AllowSudo != nil && e.AllowSudo(steps) {
		for i, step := range steps {
			steps[i] = slices.Concat([]string{e.Sudo, "-n", "-k", "--"}, step)
		}
		return steps, commands
	}
	return nil, commands
}
