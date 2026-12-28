#!/bin/sh
# Prépare une version dans dist/ : hub-ia.exe (mise à jour par la page) et l'installeur complet.
# Demande Go, NSIS (makensis) et le dossier engines à côté de src.
set -eu
cd "$(dirname "$0")/.."
root=$(cd .. && pwd)
version=${VERSION:-$(sed -n 's/^\tversion *= "\(.*\)"/\1/p' cmd/hub-ia/main.go)}
out=${OUT:-$root/dist}
mkdir -p "$out"
# windowsgui : aucune console. Le journal va dans hub-ia\data\journal.txt.
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H windowsgui ${LDFLAGS:-} -X main.version=$version" -o "$out/hub-ia.exe" ./cmd/hub-ia
cp "$out/hub-ia.exe" "$root/hub-ia.exe"
[ -n "${EXE_ONLY:-}" ] || makensis -V2 -INPUTCHARSET UTF8 "-DVERSION=$version" "-DROOT=$root" "-DOUT=$out/hub-ia-setup.exe" setup/hub-ia.nsi
ls -l "$out"
