#!/bin/sh
# Installe Hub-IA pour la personne connectée, sans droits administrateur.
# --retirer l'enlève ; modèles, conversations et réglages restent.
set -eu
from=$(cd "$(dirname "$0")" && pwd)
to=${HUBIA_DIR:-$HOME/.local/share/hub-ia}
unit=$HOME/.config/systemd/user/hub-ia.service
services() { command -v systemctl >/dev/null && systemctl --user show-environment >/dev/null 2>&1; }

if [ -x "$to/hub-ia" ]; then
  if services; then systemctl --user stop hub-ia 2>/dev/null || true; fi
  "$to/hub-ia" stop
fi
if [ "${1:-}" = --retirer ]; then
  if services; then systemctl --user disable hub-ia 2>/dev/null || true; fi
  rm -rf "$to/hub-ia" "$to/hub-ia.old" "$to/engines" "$to/README.md" "$to/hub-ia.exemple.json" "$unit"
  echo "Hub-IA est retiré. Vos modèles et conversations restent dans $HOME/hub-ia."
  exit 0
fi

mkdir -p "$to"
rm -rf "$to/engines"
cp -R "$from/hub-ia" "$from/engines" "$from/README.md" "$from/hub-ia.exemple.json" "$to/"
if services; then
  mkdir -p "$(dirname "$unit")"
  cat >"$unit" <<END
[Unit]
Description=Hub-IA

[Service]
ExecStart="$to/hub-ia"
Restart=on-failure
KillMode=mixed
TimeoutStopSec=60

[Install]
WantedBy=default.target
END
  systemctl --user daemon-reload
  systemctl --user enable hub-ia
  systemctl --user restart hub-ia
  echo "Hub-IA est lancé : http://127.0.0.1:8888/"
  echo "Adresse pour les autres appareils : page « Mon PC »."
  echo "Pour qu'il tourne sans session ouverte : sudo loginctl enable-linger $(id -un)"
else
  echo "Installé dans $to. Pour le lancer : $to/hub-ia"
fi
