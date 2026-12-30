#!/usr/bin/env bash
# Maintains the copy of Yaegi in internal/. See internal/vm/README.md.
#
#   ./update.sh v2.0.3   use another version, with the changes in internal/vm/kwyte.patch
#   ./update.sh save     write that patch, after editing one of Yaegi's files here
set -euo pipefail
cd "$(dirname "$0")"
export GOWORK=off
module=github.com/traefik/yaegi/v2
here=pkg.termer.net/kwyte/yaegi
ours="patch.go load_host.go"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# original DIR VERSION writes the files of a version, without changes.
original() {
	local from
	from=$(go mod download -json "$module@$2" | sed -n 's/^\t"Dir": "\(.*\)",$/\1/p')
	mkdir -p "$1/vm"
	cp "$from"/vm/*.go "$from"/vm/*.s "$1/vm/"
	cp "$from/LICENSE" "$1/vm/LICENSE"
	cp "$from/LICENSES/Go-BSD-3-Clause.txt" "$1/vm/LICENSE-Go"
	for p in gorelease gosources srchash stdsrc; do
		mkdir -p "$1/$p"
		cp "$from/internal/$p"/*.go "$1/$p/"
	done
	chmod -R u+w "$1"
	rm -f "$1"/*/*_test.go
	sed -i "s#$module/internal/#$here/internal/#" "$1"/*/*.go
	gofmt -w "$1"
}

case "${1:-}" in
save)
	original "$work/a" "$(go list -m -f '{{.Version}}' "$module")"
	mkdir "$work/b"
	cp -r internal/. "$work/b/"
	(cd "$work/b/vm" && rm -f $ours README.md kwyte.patch)
	# diff returns 1 if there are differences.
	(cd "$work" && diff -ru a b || [ $? -eq 1 ]) | sed -E 's/^(---|\+\+\+) ([^\t]*)\t.*/\1 \2/; /^diff /d' >internal/vm/kwyte.patch
	grep -c '^[-+][^-+]' internal/vm/kwyte.patch | sed 's/$/ changed lines/'
	;;
v2.*)
	original "$work/new" "$1"
	patch -d "$work/new" -p1 <internal/vm/kwyte.patch
	(cd internal/vm && cp $ours README.md kwyte.patch "$work/new/vm/")
	rm -rf internal
	mv "$work/new" internal
	sed -i "s/v2\.[0-9.]*, without/$1, without/" internal/vm/README.md
	go get "$module@$1"
	go mod tidy
	go vet .
	go test .
	echo "Now run: go test ./... (in the parent directory)"
	;;
*)
	sed -n '2,6s/^# \{0,1\}//p' "$0"
	exit 2
	;;
esac
