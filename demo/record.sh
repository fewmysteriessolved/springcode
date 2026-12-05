#!/bin/sh
# Records docs/demo.gif from demo/demo.tape. Run from anywhere: demo/record.sh
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
trap 'kill $mock 2>/dev/null; wait $mock 2>/dev/null; rm -rf "$work"' EXIT

go build -o "$work/spring" "$root/cmd/spring"
go build -o "$work/mockmodel" "$root/demo/mockmodel"
"$work/mockmodel" 2>/dev/null & mock=$!

# A fresh copy of the demo project, its own git repo so "Modified files" works,
# and empty session storage so no real sessions show up.
mkdir -p "$work/home/greet" "$work/data"
cp "$root"/demo/project/* "$work/home/greet/"
git -C "$work/home/greet" init -q
git -C "$work/home/greet" add -A
git -C "$work/home/greet" -c user.name=demo -c user.email=demo@example.com commit -qm init

# The config goes in the work dir too: springcode keeps prompt history beside it.
cp "$root/demo/springcode.jsonc" "$work/"

mkdir -p "$root/docs"
cd "$root"
DEMO_WORK="$work" vhs demo/demo.tape

# Shrink it: a 64-colour palette and lossy LZW keep the README GIF small.
if command -v gifsicle >/dev/null; then
	gifsicle -O3 --lossy=20 --colors 64 -b docs/demo.gif
else
	echo "gifsicle not found (brew install gifsicle): docs/demo.gif is unoptimised" >&2
fi
