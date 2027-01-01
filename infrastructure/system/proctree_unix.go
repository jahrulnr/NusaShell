//go:build linux || darwin

package system

import (
	"errors"

	"golang.org/x/sys/unix"
)

// proc is one row of the host's process table. start identifies the process
// together with its pid: a recycled pid carries another start.
type proc struct {
	pid, ppid, pgid, sid int
	start                string
}

// holdPasses bounds how often HoldTree looks for processes forked while it
// was still pausing their parents.
const holdPasses = 16

// HeldTree is a process and its descendants, paused so none can fork out of
// reach. Exactly one of Kill and Release ends the hold.
type HeldTree struct {
	members map[int]string // pid → start
}

// HoldTree pauses pid and everything that descends from it — also what left
// its process group, such as the jobs of an interactive shell or a setsid
// child. A group signal alone misses those, and killing their parent first
// would cut the only link to them. The caller must still hold pid unreaped.
// A daemon that already handed itself to init has no link left and is not
// part of the tree. A table that cannot be read answers nil, which Kill and
// Release accept.
func HoldTree(pid int) *HeldTree {
	held := &HeldTree{members: map[int]string{}}
	for range holdPasses {
		table, err := processTable()
		if err != nil {
			held.Release()
			return nil
		}
		tree := treeOf(table, pid)
		grew := false
		for p, start := range tree {
			if held.members[p] == start {
				continue
			}
			grew = true
			_ = unix.Kill(p, unix.SIGSTOP)
		}
		// A member that is no longer in the tree ended before its signal:
		// whatever took its pid must not stay paused.
		for p, start := range held.members {
			if tree[p] != start {
				_ = unix.Kill(p, unix.SIGCONT)
			}
		}
		held.members = tree
		if !grew {
			break
		}
	}
	return held
}

// Kill ends every held process. One that is already gone is done.
func (h *HeldTree) Kill() {
	if h == nil {
		return
	}
	for pid := range h.members {
		_ = unix.Kill(pid, unix.SIGKILL)
	}
}

// Release lets every held process run on.
func (h *HeldTree) Release() {
	if h == nil {
		return
	}
	for pid := range h.members {
		_ = unix.Kill(pid, unix.SIGCONT)
	}
}

// treeOf picks root and its descendants out of a table: by parent, and by the
// process group and session root leads, which keep a process whose parent
// already ended.
func treeOf(table []proc, root int) map[int]string {
	out := map[int]string{}
	for _, p := range table {
		if p.pid == root || p.pgid == root || p.sid == root {
			out[p.pid] = p.start
		}
	}
	for grew := len(out) > 0; grew; {
		grew = false
		for _, p := range table {
			if _, in := out[p.pid]; in {
				continue
			}
			if _, child := out[p.ppid]; child {
				out[p.pid] = p.start
				grew = true
			}
		}
	}
	return out
}

// ProcessStart identifies a running process beyond its pid, so a later run of
// this server can tell it from a process that reuses the pid. "" means
// unknown.
func ProcessStart(pid int) string {
	table, err := processTable()
	if err != nil {
		return ""
	}
	for _, p := range table {
		if p.pid == pid {
			return p.start
		}
	}
	return ""
}

// KillLeftover ends the process group a server that died left behind: pid and
// start as ProcessStart answered them then, and mark the KEY=value the group
// was started with. It reports whether anything was still running. A pid that
// now belongs to another process is left alone.
func KillLeftover(pid int, start, mark string) bool {
	if pid <= 1 || start == "" {
		return false
	}
	table, err := processTable()
	if err != nil {
		return false
	}
	leader := ""
	for _, p := range table {
		if p.pid == pid {
			leader = p.start
		}
	}
	switch {
	case leader == start:
		held := HoldTree(pid)
		err := unix.Kill(-pid, unix.SIGKILL)
		held.Kill()
		return err == nil || !errors.Is(err, unix.ESRCH)
	case leader != "" || !sameBoot(start):
		return false
	}
	// The leader ended while no server ran. Its group and session ids stay
	// taken as long as a member lives, and the mark says the member is ours.
	found := false
	for p := range treeOf(table, pid) {
		if processHasEnv(p, mark) {
			found = true
			held := HoldTree(p)
			_ = unix.Kill(p, unix.SIGKILL)
			held.Kill()
		}
	}
	return found
}
