#!/bin/sh
# Prépare dist/hub-ia-linux-x64.tar.gz. Demande Go, le dossier engines/voix, et LLAMA : l'archive
# officielle llama-<version>-bin-ubuntu-vulkan-x64.tar.gz, la même version que sous Windows.
set -eu
cd "$(dirname "$0")/../.."
root=$(cd .. && pwd)
version=${VERSION:-$(sed -n 's/^\tversion *= "\(.*\)"/\1/p' cmd/hub-ia/main.go)}
out=${OUT:-$root/dist}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
d=$tmp/hub-ia-linux
mkdir -p "$out" "$d/engines/llama.cpp"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w ${LDFLAGS:-} -X main.version=$version" -o "$d/hub-ia" ./cmd/hub-ia
tar xzf "${LLAMA:?archive de llama.cpp}" -C "$tmp"
for f in "$tmp"/llama-b*/lib*.so* "$tmp"/llama-b*/llama-server "$tmp"/llama-b*/llama-quantize "$tmp"/llama-b*/LICENSE; do cp -P "$f" "$d/engines/llama.cpp/"; done
cp -R "$root/engines/voix" "$d/engines/"
cp "$root/README.md" "$root/hub-ia.exemple.json" setup/linux/install.sh "$d/"
cp "$d/hub-ia" "$out/hub-ia-linux-amd64"
tar czf "$out/hub-ia-linux-x64.tar.gz" -C "$tmp" --owner=0 --group=0 hub-ia-linux
ls -l "$out"
