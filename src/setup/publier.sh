#!/bin/sh
# Publie la version préparée par build.sh. Les PC la voient ensuite dans « Mon PC ».
# Usage : setup/publier.sh "Ce qui change"
set -eu
cd "$(dirname "$0")/.."
version=$(sed -n 's/^\tversion *= "\(.*\)"/\1/p' cmd/hub-ia/main.go)
repo=$(sed -n 's/^const repo = "\(.*\)"/\1/p' cmd/hub-ia/main.go)
gh release create "v$version" ../dist/hub-ia.exe ../dist/hub-ia-setup.exe --repo "$repo" --title "Hub-IA $version" --notes "${1:?donnez les nouveautés}"
