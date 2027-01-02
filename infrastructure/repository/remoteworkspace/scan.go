package reporemoteworkspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// listScript prints a tree as NUL-separated names, folders first and ended
// by an empty name. Inside a Git worktree Git decides what is ignored;
// elsewhere the usual dependency and cache folders are left out, as in the
// local walk. A folder that cannot be read is left out, not fatal.
const listScript = `cd %s || exit 125
if command -v git >/dev/null 2>&1 && [ "$(git rev-parse --is-inside-work-tree 2>/dev/null)" = true ]; then
printf '\0'
{ git ls-files -z --cached --others --exclude-standard; printf '\0'; git ls-files -z --deleted; } 2>/dev/null
exit 0
fi
skip() { find . \( -name .git %s \) -prune -o "$@" -print0 2>/dev/null; }
skip -type d
printf '\0'
skip \( -type f -o -type l \)
exit 0`

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// scanTimeout bounds one remote listing.
const scanTimeout = 60 * time.Second

type entry struct {
	name string
	dir  bool
}

// Entries lists the tree with one remote command and visits it in the
// local walk's order. Git names files, so a worktree's empty folders do
// not appear, and a link is reported as a file whatever it points at.
func (r Remote) Entries(ctx context.Context, dir string, visit func(rel string, isDir bool) error) error {
	conn, err := r.Connect(ctx)
	if err != nil {
		return err
	}
	dir = remoteDir(dir, conn)
	if !path.IsAbs(dir) {
		return fmt.Errorf("%q is not an absolute path on the remote machine", dir)
	}
	listCtx, cancel := context.WithTimeout(ctx, scanTimeout)
	defer cancel()
	var out []byte
	if conn.Windows() {
		job, _ := json.Marshal(map[string]string{"dir": valueobject.SFTPToWindows(dir)})
		out, err = conn.Output(listCtx, windowsListScript, windowsJobStdin(job))
	} else {
		var prune strings.Builder
		for _, name := range dservice.DiscoverySkipDirNames() {
			prune.WriteString("-o -name " + quote(name) + " ")
		}
		out, err = conn.Output(listCtx, fmt.Sprintf(listScript, quote(dir), prune.String()), nil)
	}
	if err != nil {
		return fmt.Errorf("the folder %s could not be listed: %w", dir, err)
	}
	folders, files, _ := strings.Cut("\x00"+string(out), "\x00\x00")
	files, deleted, _ := strings.Cut(files, "\x00\x00")
	gone := map[string]bool{}
	for name := range strings.SplitSeq(deleted, "\x00") {
		gone[name] = true
	}
	seen := map[string]bool{}
	var list []entry
	addDir := func(name string) {
		for ; name != "." && name != "/" && !seen[name]; name = path.Dir(name) {
			seen[name] = true
			list = append(list, entry{name, true})
		}
	}
	for name := range strings.SplitSeq(folders, "\x00") {
		if name = path.Clean(name); name != "." {
			addDir(name)
		}
	}
	for name := range strings.SplitSeq(files, "\x00") {
		if name == "" || gone[name] {
			continue
		}
		name = path.Clean(name)
		addDir(path.Dir(name))
		if !seen[name] {
			seen[name] = true
			list = append(list, entry{name, false})
		}
	}
	// A folder comes right before what it holds, siblings by name.
	slices.SortFunc(list, func(a, b entry) int {
		return slices.Compare(strings.Split(a.name, "/"), strings.Split(b.name, "/"))
	})
	skipped := ""
	for _, e := range list {
		if skipped != "" && strings.HasPrefix(e.name, skipped) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		switch err := visit(e.name, e.dir); {
		case errors.Is(err, fs.SkipAll):
			return nil
		case errors.Is(err, fs.SkipDir):
			// Returned for a file, it skips the rest of the file's folder.
			if e.dir {
				skipped = e.name + "/"
			} else if parent := path.Dir(e.name); parent == "." {
				return nil
			} else {
				skipped = parent + "/"
			}
		case err != nil:
			return err
		}
	}
	return nil
}

const (
	// scanReaders is how many files one scan reads at a time: each costs a
	// few round trips, and one after another they would add up.
	scanReaders = 16
	// scanBatch bounds how many files are asked about in one command.
	scanBatch = 2000
)

// Scan reads the named files in parallel and hands them over in order. When
// the caller knows a text every match must hold, a remote grep first drops
// the files without it, so only candidates travel.
func (r Remote) Scan(ctx context.Context, dir string, req drepo.TextScan, visit func(name string, data []byte) error) error {
	conn, err := r.Connect(ctx)
	if err != nil {
		return err
	}
	s, err := r.Open(ctx, dir)
	if err != nil {
		return err
	}
	defer s.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	for batch := range slices.Chunk(req.Names, scanBatch) {
		keep := map[string]bool{}
		all := len(req.Literals) == 0
		if !all {
			if keep, err = candidates(ctx, conn, s.(*session).real, batch, req); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				all = true // no usable grep there: read every file instead
			}
		}
		texts := make([]chan []byte, len(batch))
		slots := make(chan struct{}, scanReaders)
		var wg sync.WaitGroup
		stop, halt := context.WithCancel(ctx)
		for i := range texts {
			texts[i] = make(chan []byte, 1)
		}
		wg.Go(func() {
			for i, name := range batch {
				if !all && !keep[name] {
					texts[i] <- nil
					continue
				}
				select {
				case slots <- struct{}{}:
				case <-stop.Done():
					return
				}
				wg.Go(func() {
					defer func() { <-slots }()
					texts[i] <- readText(s, name, req.MaxBytes)
				})
			}
		})
		var visitErr error
		for i, name := range batch {
			select {
			case data := <-texts[i]:
				visitErr = visit(name, data)
			case <-stop.Done():
				visitErr = stop.Err()
			}
			if visitErr != nil {
				break
			}
		}
		halt()
		wg.Wait()
		if errors.Is(visitErr, fs.SkipAll) {
			return nil
		}
		if visitErr != nil {
			return visitErr
		}
	}
	return nil
}

// readText answers a regular file's bytes, or nil for one that cannot be
// read or is larger than the caller searches.
func readText(s drepo.WorkspaceSession, name string, limit int64) []byte {
	f, info, err := s.OpenRegular(name)
	if err != nil {
		return nil
	}
	defer f.Close()
	if info.Size() > limit {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil
	}
	return data
}

// candidates asks the remote grep which files hold one of the literals. The
// C locale compares bytes, so an odd encoding cannot hide a match. A name
// with a newline cannot be told apart in the answer and is always kept.
func candidates(ctx context.Context, conn Connection, dir string, names []string, req drepo.TextScan) (map[string]bool, error) {
	keep := map[string]bool{}
	if conn.Windows() {
		return windowsCandidates(ctx, conn, dir, names, req, keep)
	}
	var list strings.Builder
	for _, name := range names {
		if strings.ContainsRune(name, '\n') {
			keep[name] = true
			continue
		}
		list.WriteString("./" + name + "\x00")
	}
	var flags strings.Builder
	flags.WriteString("-lF")
	if req.FoldCase {
		flags.WriteString("i")
	}
	for _, text := range req.Literals {
		flags.WriteString(" -e " + quote(text))
	}
	// grep's own status 1 — nothing found — makes xargs answer 123; only a
	// grep that cannot run at all (126 and up) is an error.
	out, err := conn.Output(ctx, "cd "+quote(dir)+" || exit 125\nLC_ALL=C xargs -0 grep "+flags.String()+" -- /dev/null 2>/dev/null\ncase $? in 0|1|2|123) exit 0;; *) exit 1;; esac", strings.NewReader(list.String()))
	if err != nil {
		return nil, err
	}
	for name := range strings.SplitSeq(string(out), "\n") {
		if name, ok := strings.CutPrefix(name, "./"); ok {
			keep[name] = true
		}
	}
	return keep, nil
}

// windowsCandidates is candidates for a Windows target: a PowerShell
// script reads the job — dir, literals, fold, size cap, names — as one
// JSON document on stdin and answers the names that hold a literal, one
// per line. A file that cannot be read is skipped, the same as a grep
// that never saw it.
func windowsCandidates(ctx context.Context, conn Connection, dir string, names []string, req drepo.TextScan, keep map[string]bool) (map[string]bool, error) {
	var list []string
	for _, name := range names {
		if strings.ContainsRune(name, '\n') {
			keep[name] = true
			continue
		}
		list = append(list, name)
	}
	job, _ := json.Marshal(map[string]any{
		"dir":      valueobject.SFTPToWindows(dir),
		"literals": req.Literals,
		"fold":     req.FoldCase,
		"max":      req.MaxBytes,
		"names":    list,
	})
	out, err := conn.Output(ctx, windowsCandidatesScript, windowsJobStdin(job))
	if err != nil {
		return nil, err
	}
	for name := range strings.SplitSeq(string(out), "\n") {
		if name != "" {
			keep[name] = true
		}
	}
	return keep, nil
}

// windowsJobStdin frames one JSON job for the Windows scripts: a line
// holding the job's length in characters, then the job itself. The
// scripts read exactly that many characters instead of ReadToEnd —
// Windows OpenSSH can drop the channel's end-of-file, and a script
// blocked on it would hang the call forever.
func windowsJobStdin(job []byte) io.Reader {
	// StreamReader counts UTF-16 code units, not runes: a non-BMP
	// character is two of them.
	return io.MultiReader(strings.NewReader(strconv.Itoa(len(utf16.Encode([]rune(string(job)))))+"\n"), bytes.NewReader(job))
}

// windowsDeps is the PowerShell array literal of the shared discovery skip
// names, so the remote walk leaves out the same folders the local one does.
var windowsDeps = "'" + strings.Join(dservice.DiscoverySkipDirNames(), "','") + "'"

// windowsListScript answers the same byte format as listScript — folders
// NUL-separated, an empty name, files NUL-separated, UTF-8, "/" separators —
// for a Windows target. The folder arrives as framed JSON on stdin. Inside a Git
// worktree git decides what is ignored and its own -z output is copied
// through untouched; elsewhere the tree is walked, skipping .git and the
// dependency folders, never following reparse points, and leaving out
// folders that cannot be read.
var windowsListScript = `$sr=New-Object IO.StreamReader([Console]::OpenStandardInput(),(New-Object System.Text.UTF8Encoding($false)))
$n=[int]$sr.ReadLine()
$buf=New-Object char[] $n
$got=0
while($got -lt $n){$c=$sr.Read($buf,$got,$n-$got);if($c -le 0){break};$got+=$c}
$j=[string]::new($buf,0,$got)|ConvertFrom-Json
$root=$j.dir
$out=[Console]::OpenStandardOutput()
$enc=New-Object System.Text.UTF8Encoding($false)
function W([string]$s){$b=$enc.GetBytes($s);$out.Write($b,0,$b.Length)}
$deps=` + windowsDeps + `
$git=$null
$g=Get-Command git.exe -ErrorAction SilentlyContinue|Select-Object -First 1
if($g){$git=$g.Source}
function GitLs([string]$a){
$psi=[Diagnostics.ProcessStartInfo]::new()
$psi.FileName=$git
$psi.WorkingDirectory=$root
$psi.Arguments='ls-files -z '+$a
$psi.UseShellExecute=$false
$psi.RedirectStandardOutput=$true
$psi.RedirectStandardError=$true
$psi.CreateNoWindow=$true
$p=[Diagnostics.Process]::Start($psi)
$null=$p.StandardError.ReadToEndAsync()
$p.StandardOutput.BaseStream.CopyTo($out)
$p.WaitForExit()
}
if($git){
$inside=& $git -C $root rev-parse --is-inside-work-tree 2>$null
if("$inside" -eq 'true'){
W ([char]0)
GitLs '--cached --others --exclude-standard'
W ([char]0)
GitLs '--deleted'
$out.Flush()
exit 0
}}
$dirs=New-Object System.Collections.Generic.List[string]
$files=New-Object System.Collections.Generic.List[string]
function Walk([string]$p){
try{$items=Get-ChildItem -LiteralPath $p -Force -ErrorAction Stop}catch{return}
foreach($i in $items){
if($i.Name -ceq '.git' -or $deps -ccontains $i.Name){continue}
$rel=$i.FullName.Substring($root.Length).TrimStart('\','/') -replace '\\','/'
if($i.PSIsContainer){
if($i.Attributes -band [IO.FileAttributes]::ReparsePoint){$files.Add($rel)}else{$dirs.Add($rel);Walk $i.FullName}
}else{$files.Add($rel)}
}
}
Walk $root
foreach($d in $dirs){W ($d+[char]0)}
W ([char]0)
foreach($f in $files){W ($f+[char]0)}
$out.Flush()
`

// windowsCandidatesScript is the Windows answer to candidates: the job —
// dir, literals, fold, size cap, names — arrives as one JSON document on
// stdin, and the names holding a literal come back one per line. Matching
// is ordinal, case-folded when asked, over the file's UTF-8 text, and a
// file over the cap is skipped the way readText would skip it.
const windowsCandidatesScript = `$sr=New-Object IO.StreamReader([Console]::OpenStandardInput(),(New-Object System.Text.UTF8Encoding($false)))
$n=[int]$sr.ReadLine()
$buf=New-Object char[] $n
$got=0
while($got -lt $n){$c=$sr.Read($buf,$got,$n-$got);if($c -le 0){break};$got+=$c}
$j=[string]::new($buf,0,$got)|ConvertFrom-Json
$root=$j.dir
$out=[Console]::OpenStandardOutput()
$enc=New-Object System.Text.UTF8Encoding($false)
$cmp=[StringComparison]::Ordinal
if($j.fold){$cmp=[StringComparison]::OrdinalIgnoreCase}
$lits=@($j.literals)
foreach($n in @($j.names)){
$p=Join-Path $root ($n -replace '/','\')
try{$i=Get-Item -LiteralPath $p -Force -ErrorAction Stop}catch{continue}
if($i.PSIsContainer -or $i.Length -gt $j.max){continue}
try{$t=[IO.File]::ReadAllText($p)}catch{continue}
foreach($l in $lits){if($t.IndexOf($l,$cmp) -ge 0){$b=$enc.GetBytes($n+[char]10);$out.Write($b,0,$b.Length);break}}
}
$out.Flush()
`
