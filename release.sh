#!/bin/sh
# SPDX-License-Identifier: GPL-3.0-or-later
# Builds the programs for all supported systems into dist/, with checksums.
set -eu
cd "$(dirname "$0")"
./licences.sh
git diff --quiet -- THIRD_PARTY_LICENSES.txt || { echo "THIRD_PARTY_LICENSES.txt has changed, commit it first" >&2; exit 1; }
mkdir -p dist
rm -rf dist/ivaldi-* dist/SHA256SUMS
for t in linux/arm64 linux/amd64 linux/arm linux/riscv64 windows/amd64 darwin/arm64 darwin/amd64; do
	os=${t%/*} arch=${t#*/} ext=
	[ "$os" = windows ] && ext=.exe
	echo "$t"
	GOOS=$os GOARCH=$arch GOARM=7 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "dist/ivaldi-$os-$arch$ext" .
done
# For the Mac also as an application that starts with a double click.
version=$(sed -n 's/^const version = "\(.*\)"$/\1/p' main.go)
[ -n "$version" ]
for arch in arm64 amd64; do
	app=dist/mac/ivaldi.app/Contents
	rm -rf dist/mac "dist/ivaldi-mac-app-$arch.zip"
	mkdir -p "$app/MacOS" "$app/Resources"
	sed "s/@VERSION@/$version/" mac/Info.plist > "$app/Info.plist"
	cp mac/ivaldi.icns LICENSE THIRD_PARTY_LICENSES.txt "$app/Resources/"
	install -m755 "dist/ivaldi-darwin-$arch" "$app/MacOS/ivaldi"
	(cd dist/mac && zip -qrX "../ivaldi-mac-app-$arch.zip" ivaldi.app)
done
rm -rf dist/mac
cd dist && sha256sum ivaldi-* > SHA256SUMS
