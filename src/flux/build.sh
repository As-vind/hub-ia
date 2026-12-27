#!/bin/sh
# Compile flux.dll pour les binaires Windows officiels de llama.cpp (même version que les en-têtes).
#   build.sh <sources llama.cpp> <dossier de ggml-base.dll et ggml.dll> <dossier de sortie>
# Demande mingw-w64 (g++ posix, gendef, dlltool).
set -e
here=$(cd "$(dirname "$0")" && pwd); src=$1; bin=$(cd "$2" && pwd); out=$(mkdir -p "$3" && cd "$3" && pwd)
tmp=$(mktemp -d); cd "$tmp"
for d in ggml-base ggml; do
    gendef "$bin/$d.dll" >/dev/null 2>&1
    x86_64-w64-mingw32-dlltool -d $d.def -D $d.dll -l lib$d.a
done
x86_64-w64-mingw32-g++-posix -std=c++17 -O2 -Wall -Wextra -Wno-unused-function -D_WIN32_WINNT=0x0A00 -shared -static -s \
    -I"$src/ggml/include" -I"$src/ggml/src" -o "$out/flux.dll" "$here/ggml-flux.cpp" -L. -lggml -lggml-base
rm -r "$tmp"
