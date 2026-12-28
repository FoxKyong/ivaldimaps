#!/bin/sh
# SPDX-License-Identifier: GPL-3.0-or-later
# Builds the programs for all supported systems into dist/, with checksums.
set -eu
cd "$(dirname "$0")"
./licences.sh
git diff --quiet -- THIRD_PARTY_LICENSES.txt || { echo "THIRD_PARTY_LICENSES.txt has changed, commit it first" >&2; exit 1; }
mkdir -p dist
rm -f dist/ivaldi-* dist/SHA256SUMS
for t in linux/arm64 linux/amd64 linux/arm windows/amd64 darwin/arm64 darwin/amd64; do
	os=${t%/*} arch=${t#*/} ext=
	[ "$os" = windows ] && ext=.exe
	echo "$t"
	GOOS=$os GOARCH=$arch GOARM=7 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "dist/ivaldi-$os-$arch$ext" .
done
cd dist && sha256sum ivaldi-* > SHA256SUMS
