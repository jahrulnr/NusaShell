//go:build linux

package system

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// bootID tells this boot's process start times from an earlier one's.
var bootID = sync.OnceValue(func() string {
	b, err := os.ReadFile(filepath.Join(procRoot, "sys/kernel/random/boot_id"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
})

func sameBoot(start string) bool {
	boot, _, _ := strings.Cut(start, "/")
	return boot != "" && boot == bootID()
}

// processTable lists the running processes. Zombies are left out: nothing
// can be done to one.
func processTable() ([]proc, error) {
	dir, err := os.Open(procRoot)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	table := make([]proc, 0, len(names))
	for _, name := range names {
		pid, err := strconv.Atoi(name)
		if err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(procRoot, name, "stat"))
		if err != nil {
			continue // ended since the listing
		}
		// The command name is in parentheses and may hold anything, so the
		// fields are counted from its last ")": state, ppid, pgrp, session,
		// … and the start time as the 20th.
		_, rest, ok := strings.Cut(string(raw[max(0, bytes.LastIndexByte(raw, ')')):]), ") ")
		fields := strings.Fields(rest)
		if !ok || len(fields) < 20 || fields[0] == "Z" || fields[0] == "X" {
			continue
		}
		p := proc{pid: pid, start: bootID() + "/" + fields[19]}
		p.ppid, _ = strconv.Atoi(fields[1])
		p.pgid, _ = strconv.Atoi(fields[2])
		p.sid, _ = strconv.Atoi(fields[3])
		table = append(table, p)
	}
	return table, nil
}

// processHasEnv reports whether a process was started with exactly this
// KEY=value.
func processHasEnv(pid int, mark string) bool {
	env, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "environ"))
	if err != nil || mark == "" {
		return false
	}
	for kv := range bytes.SplitSeq(env, []byte{0}) {
		if string(kv) == mark {
			return true
		}
	}
	return false
}
