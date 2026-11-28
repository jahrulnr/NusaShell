#!/bin/sh
# Sampler RSS per-proses di dalam cgroup nusashell.service.
#
# Kenapa ada: sampler sistem (/usr/local/bin/mem-audit-sample) hanya mencatat total
# cgroup, sehingga lonjakan 33.9GB pada 2026-11-26 11:41 tidak bisa diatribusikan ke
# proses mana pun. Skrip ini mencatat total cgroup, pembagian memori anon/file/shmem/
# kernel/pagetables, dan 5 proses teratas dengan identitas induknya.
#
# Dijalankan sebagai service user sendiri (app.slice/nusashell-procsampler.service),
# sibling dari nusashell.service — bukan di dalam cgroup korbannya, jadi ia selamat
# ketika systemd-oomd atau kernel membunuh NusaShell.
#
# Format CSV v3:
# ts,cgroup_mb,anon_mb,file_mb,shmem_mb,kernel_mb,pagetables_mb,pid|ppid|pgid|sid|starttime|nama|cmdline|anonMB|parentcomm|parentcmdline ...
# Spasi di dalam cmdline diganti "_" supaya tiap proses tetap satu token; comma dan pipe
# diganti "_" supaya struktur CSV/entri tidak rusak. Pencatatan comm/cmdline lossy dan
# dipotong 120 karakter. starttime adalah field starttime /proc/<pid>/stat dalam clock
# tick sejak boot, cukup untuk resolution journal selama boot ini. Snapshot /proc adalah
# best-effort: proses atau induknya dapat keluar di tengah sampel.
set -u

CG=${CG:-/sys/fs/cgroup/user.slice/user-1000.slice/user@1000.service/app.slice/nusashell.service}
OUT=${OUT:-$HOME/.local/state/mem-audit/nusashell-procs.csv}
FLAG=${FLAG:-$HOME/.local/state/mem-audit/spike.flag}
FMTFLAG=${FMTFLAG:-${OUT%/*}/.format-v3}
WARN_MB=${WARN_MB:-6000}   # peringatan dini; bisa ditimpa lewat env saat menguji

[ -r "$CG/memory.current" ] || exit 0

mb() { awk -v v="${1:-0}" 'BEGIN{printf "%.0f", v/1048576}'; }

# memory.stat v2 melaporkan byte. Nilai ini mentah dan tidak saling aditif: shmem
# termasuk dalam file, sedangkan pagetables termasuk dalam kernel. anon tetap kolom ketiga
# supaya kontinuitas dengan v2 mudah diperiksa; file/shmem/kernel/pagetables menjawab
# lonjakan non-anon yang selama ini tidak bisa diatribusikan.
set -- $(awk 'BEGIN{a=f=s=k=p=0}
    $1=="anon"{a=$2} $1=="file"{f=$2} $1=="shmem"{s=$2} $1=="kernel"{k=$2} $1=="pagetables"{p=$2}
    END{print a, f, s, k, p}' "$CG/memory.stat" 2>/dev/null)
anon_b=${1:-0}; file_b=${2:-0}; shmem_b=${3:-0}; kernel_b=${4:-0}; pagetables_b=${5:-0}

cur_mb=$(mb "$(cat "$CG/memory.current" 2>/dev/null)")
anon_mb=$(mb "$anon_b")
file_mb=$(mb "$file_b")
shmem_mb=$(mb "$shmem_b")
kernel_mb=$(mb "$kernel_b")
pagetables_mb=$(mb "$pagetables_b")
ts=$(date '+%Y-%m-%d %H:%M:%S')

# Bersihkan satu field teks /proc menjadi token aman untuk CSV pipe-entry. Newline/NUL/
# tab diratakan dulu, baru truncation 120 karakter dilakukan supaya embedded newline tidak
# memberi tiap segmen jatah 120 karakter sendiri. Hanya tr+awk supaya enrichment lima
# proses teratas tidak menjadi process-spawn storm.
clean_field() {
    tr '\0\n\r\t' '    ' \
        | awk '{gsub(/[,|]/,"_"); gsub(/ +/," "); sub(/^ /,""); sub(/ $/,""); gsub(/ /,"_"); printf "%s", substr($0,1,120)} END{printf "\n"}'
}

# Identitas satu proses terpilih. Identitas induk dibaca tanpa ambang memori — induk
# yang kecil pun sering satu-satunya penjelas siapa menelurkan anak besar itu; bila induk
# sudah keluar namun masih zombie/proc-nya ada, datanya tetap tercatat.
proc_entry() {
    ak=$1; p=$2; ppid=$3; pgid=$4; sid=$5; starttime=$6
    case $ak in ''|*[!0-9]*) return 0;; esac

    nm=$(clean_field 2>/dev/null < "/proc/$p/comm")
    [ -n "$nm" ] || nm="-"
    cl="-"
    if [ -r "/proc/$p/cmdline" ]; then
        cl=$(clean_field 2>/dev/null < "/proc/$p/cmdline")
        [ -n "$cl" ] || cl="-"
    fi

    pcm="-"; pcl="-"
    if [ "$ppid" != "0" ] && [ -r "/proc/$ppid/comm" ]; then
        pcm=$(clean_field 2>/dev/null < "/proc/$ppid/comm")
        [ -n "$pcm" ] || pcm="-"
        if [ -r "/proc/$ppid/cmdline" ]; then
            pcl=$(clean_field 2>/dev/null < "/proc/$ppid/cmdline")
            [ -n "$pcl" ] || pcl="-"
        fi
    fi

    amb=$(( (ak + 512) / 1024 ))
    printf '%s|%s|%s|%s|%s|%s|%s|%s|%s|%s\n' \
        "$p" "$ppid" "$pgid" "$sid" "$starttime" "$nm" "$cl" "$amb" "$pcm" "$pcl"
}

# Fase 1 scan sengaja murah dan hampir seluruhnya shell builtin: baca stat/status semua
# proses, urutkan RssAnon kB mentah, baru lima teratas yang diperkaya. Ini menjaga sampler
# tetap ringan tepat ketika sistem sedang di bawah tekanan memori. /proc/<pid>/stat diparse
# sesudah ')' terakhir karena comm dapat memuat spasi/parenthesis. Setelah comm, posisi
# field adalah: state(1), ppid(2), pgrp(3), session(4), ..., starttime(20).
scan=$(
    while IFS= read -r p; do
        [ -r "/proc/$p/stat" ] || continue
        [ -r "/proc/$p/status" ] || continue
        st=
        while IFS= read -r line; do st="$st$line "; done 2>/dev/null < "/proc/$p/stat"
        [ -n "$st" ] || continue
        rest=${st##*) }
        set -- $rest
        ppid=${2:-0}; pgid=${3:-0}; sid=${4:-0}; starttime=${20:-0}

        ak=
        while read -r key val extra; do
            if [ "$key" = "RssAnon:" ]; then ak=$val; break; fi
        done 2>/dev/null < "/proc/$p/status"
        case $ak in ''|*[!0-9]*) continue;; esac
        printf '%s|%s|%s|%s|%s|%s\n' "$ak" "$p" "$ppid" "$pgid" "$sid" "$starttime"
    done 2>/dev/null < "$CG/cgroup.procs" \
    | sort -t'|' -k1,1 -nr \
    | head -n 5
)

# Fase 2: comm/cmdline proses dan induknya hanya untuk pemenang top-five.
top=$(printf '%s\n' "$scan" \
      | while IFS='|' read -r ak p ppid pgid sid starttime; do
            [ -n "$p" ] && proc_entry "$ak" "$p" "$ppid" "$pgid" "$sid" "$starttime"
        done \
      | paste -sd' ')
[ -z "$top" ] && top="-"

format_header() {
    printf '# format v3: columns ts,cgroup_mb,anon_mb,file_mb,shmem_mb,kernel_mb,pagetables_mb,top; entry pid|ppid|pgid|sid|starttime|nama|cmdline|anonMB|parentcomm|parentcmdline\n'
}

mkdir -p "${OUT%/*}" 2>/dev/null
# Tandai peralihan format sekali saja. Marker dibuat hanya setelah header benar-benar
# berhasil ditulis; kalau append gagal, percobaan berikutnya masih boleh menulis header.
if [ ! -e "$FMTFLAG" ]; then
    if format_header >> "$OUT"; then
        : > "$FMTFLAG"
    fi
fi
printf '%s,%s,%s,%s,%s,%s,%s,%s\n' "$ts" "$cur_mb" "$anon_mb" "$file_mb" "$shmem_mb" "$kernel_mb" "$pagetables_mb" "$top" >> "$OUT"

# rotasi: simpan 20k baris terakhir kalau sudah lewat 40k, dengan header v3 tetap di awal
# supaya reader tidak kehilangan satu-satunya penanda bentuk baris.
if [ "$(wc -l 2>/dev/null < "$OUT" || echo 0)" -gt 40000 ]; then
    if [ -e "$FMTFLAG" ]; then
        format_header > "$OUT.tmp" || { rm -f "$OUT.tmp"; exit 1; }
    else
        : > "$OUT.tmp" || exit 1
    fi
    if tail -n 20000 "$OUT" | awk '!/^# format v3:/' >> "$OUT.tmp"; then
        mv "$OUT.tmp" "$OUT"
    else
        rm -f "$OUT.tmp"
    fi
fi

# lonjakan: catat ke flag + notifikasi desktop + syslog (notify-send tak terpasang di sini)
if [ "$cur_mb" -ge "$WARN_MB" ]; then
    printf '%s,%s,%s,%s,%s,%s,%s,%s\n' "$ts" "$cur_mb" "$anon_mb" "$file_mb" "$shmem_mb" "$kernel_mb" "$pagetables_mb" "$top" >> "$FLAG"
    first=$(printf '%s' "$top" | cut -d' ' -f1)
    msg="cgroup ${cur_mb}MB anon ${anon_mb}MB file ${file_mb}MB shmem ${shmem_mb}MB kernel ${kernel_mb}MB pagetables ${pagetables_mb}MB (plafon 12288MB); teratas: ${first}"
    if command -v notify-send >/dev/null 2>&1; then
        notify-send -u critical "NusaShell memory spike" "$msg" 2>/dev/null || true
    elif command -v gdbus >/dev/null 2>&1; then
        gdbus call --session --dest org.freedesktop.Notifications \
            --object-path /org/freedesktop/Notifications \
            --method org.freedesktop.Notifications.Notify \
            "nusashell-sampler" 0 "" "NusaShell memory spike" "$msg" "[]" "{}" 0 \
            >/dev/null 2>&1 || true
    fi
    command -v logger >/dev/null 2>&1 && logger -t nusashell-spike "$msg" 2>/dev/null || true
fi

exit 0
