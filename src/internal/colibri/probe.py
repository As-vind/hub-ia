"""Interroge le code de colibri lui-meme : la liste des architectures GGUF qu'il
importe et les dossiers safetensors qu'il reconnait. Rien n'est recopie ici, donc
une mise a jour de colibri est prise en compte sans toucher a VsOllama."""
import json
import os
import sys

root, action = sys.argv[1], sys.argv[2]
sys.path[:0] = [root, os.path.join(root, "tools")]
if action == "arches":
    import gguf_import
    out = {"arches": sorted(gguf_import.ARCHES)}
else:
    from family_registry import resolve_model
    try:
        family = resolve_model(sys.argv[3]).descriptor
        out = {"family": family.id, "text": family.modality == "text",
               "image": bool(getattr(family.capabilities, "image", False))}
    except Exception as error:  # la raison est montree telle quelle dans l'interface
        out = {"error": str(error).splitlines()[0]}
print(json.dumps(out))
