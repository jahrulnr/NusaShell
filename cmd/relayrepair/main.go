// Command relayrepair rewrites historical conversation files on a store
// copy: relay heads that were stored as text, and agentOptions objects
// stored as {id: value}. It is a one-shot tool. The running service is
// not a caller.
package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	dry := flag.Bool("dry-run", false, "count each class and write nothing")
	apply := flag.Bool("apply", false, "backup originals, then rewrite atomically")
	store := flag.String("store", "", "storage root, the directory that contains conversations/")
	backup := flag.String("backup", "", "where to copy originals (default: <store>/.relay-repair-backup/<utc>)")
	flag.Parse()
	if *store == "" || *dry == *apply {
		fmt.Fprintln(os.Stderr, "usage: relayrepair --store DIR (--dry-run | --apply) [--backup DIR]")
		os.Exit(2)
	}
	rep, err := Repair(*store, Options{Apply: *apply, BackupDir: *backup})
	if rep.Store != "" {
		fmt.Fprint(os.Stdout, rep.String())
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "relayrepair: %v\n", err)
		os.Exit(1)
	}
}
