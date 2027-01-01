#!/bin/sh
# SPDX-License-Identifier: GPL-3.0-or-later
# Collects the licences of everything that is linked into the programs.
set -eu
cd "$(dirname "$0")"
[ -f THIRD_PARTY_LICENSES.txt ] || touch THIRD_PARTY_LICENSES.txt # the program embeds it
modules=
for t in linux/arm64 linux/amd64 linux/arm linux/riscv64 windows/amd64 darwin/arm64 darwin/amd64; do
	list=$(GOOS=${t%/*} GOARCH=${t#*/} CGO_ENABLED=0 go list -deps \
		-f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' .)
	modules="$modules
$list"
done
modules=$(echo "$modules" | sed '/^$/d' | sort -u)
[ -n "$modules" ] || { echo "no libraries found" >&2; exit 1; }
{
	echo "Libraries in this program and their licences"
	echo
	echo "==== Go standard library and runtime, https://go.dev ===="
	echo
	# Some systems keep the text outside of GOROOT.
	cat "$(go env GOROOT)/LICENSE" 2>/dev/null || cat /usr/share/licenses/go/LICENSE
	echo "$modules" | while read -r path version dir; do
		echo
		echo "==== $path $version ===="
		n=0
		for f in "$dir"/LICEN[SC]E* "$dir"/COPYING* "$dir"/NOTICE*; do
			[ -f "$f" ] || continue
			echo
			cat "$f"
			n=1
		done
		[ $n = 1 ] || { echo "no licence file: $path" >&2; exit 1; }
	done
	echo
	echo "==== Noto Sans, https://notofonts.github.io ===="
	echo
	cat fonts/OFL.txt
	echo
	echo "==== MapLibre GL JS, https://github.com/maplibre/maplibre-gl-js ===="
	echo
	cat web/maplibre/LICENSE.txt
	echo
	cat web/maplibre/LIBRARIES.txt
} > THIRD_PARTY_LICENSES.tmp
mv THIRD_PARTY_LICENSES.tmp THIRD_PARTY_LICENSES.txt
