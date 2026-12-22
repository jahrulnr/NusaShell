#!/usr/bin/env bash
# Builds a signed APT repository for NusaShell Desktop from one .deb:
#
#   APT_GPG_PRIVATE_KEY="$(cat key.asc)" scripts/build-apt-repo.sh <outdir> <deb>
#
# <outdir> gets the repo layout GitHub Pages serves under /apt/:
#   pool/main/n/nusashell-desktop/<deb>
#   dists/stable/main/binary-amd64/Packages{,.gz}
#   dists/stable/{Release,InRelease,Release.gpg}
#   nusashell.gpg            (binary public key for /usr/share/keyrings)
#
# APT_GPG_PRIVATE_KEY is the armored, passphrase-less private key; it is
# imported into a throwaway GNUPGHOME that is removed on exit.
set -euo pipefail

die() {
  echo "build-apt-repo: $*" >&2
  exit 1
}

[ $# -eq 2 ] || die "usage: build-apt-repo.sh <outdir> <deb>"
outdir=$1
deb=$2
[ -n "${APT_GPG_PRIVATE_KEY:-}" ] || die "APT_GPG_PRIVATE_KEY is not set"
[ -f "$deb" ] || die "no such file: $deb"

if [ -e "$outdir" ] && [ -n "$(ls -A "$outdir" 2>/dev/null)" ]; then
  die "$outdir is not empty"
fi
mkdir -p "$outdir"

GNUPGHOME=$(mktemp -d)
chmod 700 "$GNUPGHOME"
trap 'rm -rf "$GNUPGHOME"' EXIT
export GNUPGHOME

printf '%s\n' "$APT_GPG_PRIVATE_KEY" | gpg --batch --quiet --import
fingerprint=$(gpg --batch --with-colons --list-secret-keys | awk -F: '$1 == "fpr" { print $10; exit }')
[ -n "$fingerprint" ] || die "no secret key fingerprint after import"

mkdir -p "$outdir/pool/main/n/nusashell-desktop" \
         "$outdir/dists/stable/main/binary-amd64"
cp "$deb" "$outdir/pool/main/n/nusashell-desktop/"

cd "$outdir"
apt-ftparchive packages pool > dists/stable/main/binary-amd64/Packages
gzip -9 -c dists/stable/main/binary-amd64/Packages > dists/stable/main/binary-amd64/Packages.gz
# Write Release outside dists/stable first: a Release already sitting in the
# tree would be hashed into its own checksum list.
apt-ftparchive release dists/stable \
  -o APT::FTPArchive::Release::Origin=NusaShell \
  -o APT::FTPArchive::Release::Label=NusaShell \
  -o APT::FTPArchive::Release::Suite=stable \
  -o APT::FTPArchive::Release::Codename=stable \
  -o APT::FTPArchive::Release::Architectures=amd64 \
  -o APT::FTPArchive::Release::Components=main \
  > "$GNUPGHOME/Release"
mv "$GNUPGHOME/Release" dists/stable/Release
gpg --batch --yes --quiet --pinentry-mode loopback --local-user "$fingerprint" \
  --clearsign --output dists/stable/InRelease dists/stable/Release
gpg --batch --yes --quiet --pinentry-mode loopback --local-user "$fingerprint" \
  --armor --detach-sign --output dists/stable/Release.gpg dists/stable/Release
gpg --batch --quiet --export "$fingerprint" > nusashell.gpg

echo "build-apt-repo: signed repo at $outdir (key $fingerprint)"
