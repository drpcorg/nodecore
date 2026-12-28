#!/usr/bin/env bash
# Installs the pinned arbitre (https://arbitre.jdx.dev) into the directory
# given as the argument. Used by .github/workflows/arbitre.yml and `make init`.
set -euo pipefail

VERSION=3.0.0
# sha256 of the release's arbitre_<version>_checksums.txt, which holds the
# sha256 of the archive of every platform.
CHECKSUMS_SHA256=91a1e88b99b404d774b4e2bf0d8009f9c5144f83e3947a47c60a9b403672920b

dest=${1:?usage: install-arbitre.sh <directory>}

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$(uname -m)" in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
*)
	echo "arbitre has no build for $(uname -m)" >&2
	exit 1
	;;
esac

sha256() {
	if command -v sha256sum >/dev/null; then
		sha256sum "$1" | cut -d' ' -f1
	else
		shasum -a 256 "$1" | cut -d' ' -f1
	fi
}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

url="https://github.com/jdx/arbitre/releases/download/v${VERSION}"
checksums="arbitre_${VERSION}_checksums.txt"
tgz="arbitre_${VERSION}_${os}_${arch}.tar.gz"
curl -fsSLo "$tmp/$checksums" "$url/$checksums"
curl -fsSLo "$tmp/$tgz" "$url/$tgz"

if [ "$(sha256 "$tmp/$checksums")" != "$CHECKSUMS_SHA256" ]; then
	echo "$checksums does not match the pinned sha256" >&2
	exit 1
fi
expected=$(awk -v f="$tgz" '$2 == f { print $1 }' "$tmp/$checksums")
if [ -z "$expected" ] || [ "$(sha256 "$tmp/$tgz")" != "$expected" ]; then
	echo "$tgz does not match $checksums" >&2
	exit 1
fi

mkdir -p "$dest"
tar -xzf "$tmp/$tgz" -C "$dest" arbitre
echo "arbitre $VERSION installed to $dest"
