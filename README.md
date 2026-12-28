# Hub-IA 2.3

Un dossier de modèles, un port, le bon moteur. Hub-IA examine le PC (carte graphique,
RAM, processeur, SSD), lit l'en-tête de chaque modèle et choisit seul où le mettre et avec
quel moteur : `llama-server` (llama.cpp) ou colibrì pour les très gros MoE.

## Démarrer sous Windows

Le plus simple : lancer `hub-ia-setup.exe`. Il n'exige pas d'être administrateur, crée les raccourcis et
peut lancer Hub-IA avec Windows. Le fichier n'est pas signé : si Windows affiche « Windows a protégé
votre ordinateur », cliquer sur « Informations complémentaires », puis « Exécuter quand même ».

Sans installer :

1. Décompresser le zip dans un dossier à vous, par exemple `C:\Hub-IA` (pas « Program Files »,
   où Windows interdit d'ajouter des fichiers). llama.cpp, colibrì et Python sont dedans.
2. Lancer `hub-ia.exe`. Ollama peut rester ouvert : il garde le port 11434, Hub-IA prend le 8888.
3. La page s'ouvre toute seule (http://127.0.0.1:8888/) : « Modèles », puis « Adaptés à mon PC ».

Avec une carte NVIDIA, Hub-IA télécharge une seule fois son moteur CUDA (750 à 900 Mo, sur la
page officielle de llama.cpp et de colibrì, contrôlé par empreinte). L'avancement s'affiche dans
« Mon PC » ; une coupure est reprise. En attendant, et pour toujours avec une carte AMD ou Intel,
la carte passe par Vulkan, déjà dans le zip.

### Ouvrir, quitter, lire le journal

Hub-IA tourne sans fenêtre. Son icône est près de l'horloge de Windows, parfois derrière la petite flèche :

- un clic ouvre la page ; un clic droit propose aussi « Voir le journal » et « Quitter Hub-IA » ;
- fermer la page ou le navigateur n'arrête rien : une réponse ou un téléchargement en cours continue ;
- « Quitter Hub-IA », ici ou dans « Mon PC », arrête aussi les moteurs et rend la mémoire ;
- pour le rouvrir : menu Démarrer, « Hub-IA ». S'il tourne déjà, la page s'ouvre, sans en lancer un second.

Le journal est dans `hub-ia\data\journal.txt`, dans votre dossier personnel. Au démarrage, au-delà de 5 Mo,
l'ancien devient `journal-avant.txt`. Dans un terminal, `hub-ia.exe scan` et `hub-ia.exe stop` marchent toujours.

## Démarrer sous Linux

Sur un PC ou un serveur x64 récent (Ubuntu 22.04, Debian 12 ou plus) :

```
tar xzf hub-ia-linux-x64.tar.gz
./hub-ia-linux/install.sh
```

Sans droits administrateur, Hub-IA s'installe dans `~/.local/share/hub-ia`, démarre et se relance avec la session
(service systemd de l'utilisateur). Les modèles vont dans `~/hub-ia/models`. Pour qu'il reste allumé sans session
ouverte : `sudo loginctl enable-linger $USER`. `./hub-ia-linux/install.sh --retirer` l'enlève et garde modèles et
conversations. llama.cpp (processeur et Vulkan) et la voix de lecture sont compris ; colibrì, CUDA et la dictée, non.

### Mettre à jour

Une fois par jour, Hub-IA demande à GitHub s'il existe une version plus récente ; rien d'autre n'est
envoyé, et `"check_update": false` l'empêche. Dans « Mon PC », « Installer la mise à jour » télécharge le
programme, contrôle son empreinte, l'installe et redémarre. Si la nouvelle version ne démarre pas,
l'ancienne revient toute seule. Rien ne s'installe sans votre clic.

Les moteurs (llama.cpp, colibrì) ne sont pas changés par ce bouton. Pour eux, relancer le dernier
`hub-ia-setup.exe` : modèles, conversations et configuration restent.

### Désinstaller

Paramètres de Windows, « Applications installées », Hub-IA. Vos modèles sont
toujours gardés. Les conversations aussi, sauf si vous cochez « Conversations et réglages ».

### Venir de VsOllama (version 1)

Hub-IA est le nouveau nom de VsOllama. Au premier lancement, il copie vos conversations et
réglages de `vsollama\data` vers `hub-ia\data`, dans votre dossier personnel, et continue de lire
les modèles de `vsollama\models` sans les déplacer. `vsollama.json` sert tant que `hub-ia.json`
n'existe pas. Rien n'est effacé. **Le port change** : les applications réglées sur 11434 pour
VsOllama doivent passer sur 8888.

### Depuis un autre appareil

Sur le même réseau, ouvrir `http://<adresse du PC>:8888/` dans un navigateur. « Mon PC » affiche l'adresse
exacte. Au premier lancement, Windows demande s'il faut autoriser Hub-IA sur le réseau : accepter pour les
réseaux privés. Sans cela, seul ce PC voit la page.

- Il n'y a **pas de mot de passe** : chaque appareil du réseau peut discuter et lire les conversations.
- Agir sur le PC, régler l'agent, effacer un modèle ou une conversation, vider le Savoir et mettre à jour ne se font que sur le PC lui-même.
- Le micro (dictée et conversation) ne marche que sur le PC : les navigateurs l'interdisent aux adresses `http` d'un autre appareil.
- Une demande venue d'Internet est refusée.
- `"listen": "127.0.0.1:8888"`, dans `hub-ia.json`, réserve la page à ce PC.

### Avec ou sans Ollama

Hub-IA n'a pas besoin d'Ollama : ses moteurs, son port et son dossier de modèles sont à lui. Si Ollama est
installé, ses modèles apparaissent en plus dans la liste, et eux seuls demandent qu'il le reste.
`"ollama": "off"` les cache.

### L'adresse : http://127.0.0.1:8888/

Jusqu'à la version 2.2, c'était le port 11435. Il répond toujours, en plus : rien à changer dans les
applications déjà réglées. Si un autre programme occupe 8888 (Jupyter, par exemple), Hub-IA s'ouvre sur
11435. `listen`, dans `hub-ia.json`, impose une adresse ; elle est alors la seule.

## Carte NVIDIA : quel moteur

| Carte et pilote | Moteur |
|---|---|
| RTX 30, 40, 50 seules, pilote 580 ou plus | CUDA 13.5 (667 Mo) |
| une carte plus ancienne (GTX 900 à RTX 20), ou pilote 551.61 à 579 | CUDA 12.4 (801 Mo) |
| pilote plus ancien | Vulkan, avec un message qui demande de mettre à jour le pilote |

colibrì reçoit aussi sa version CUDA (93 Mo) à partir des RTX 30 ; en dessous, il garde Vulkan.
`"auto_engine": false` empêche ce téléchargement au démarrage.

Sans Internet, déposer dans `engines`, sans les décompresser, les zip officiels
`cudart-llama-bin-win-cuda-13.5-x64.zip`, `llama-b13665-bin-win-cuda-13.5-x64.zip` et
`colibri-v2.4.0-windows-x86_64-cuda.zip` : Hub-IA les vérifie et les installe au démarrage.

## Plusieurs cartes graphiques

Toutes les cartes que llama.cpp voit travaillent ensemble, même de modèles ou de marques
différents. La puce graphique du processeur est laissée de côté quand il y a une vraie carte.

- **Modèle trop gros pour une carte** : il est réparti sur toutes. Deux cartes de 12 Go en portent
  un d'environ 20 Go sans passer par la RAM (chaque carte garde 1 Go pour l'affichage et le calcul).
- **Modèle qui tient sur une carte** : la plus rapide le prend entier au départ.
- **Encore plus gros** : cartes, puis RAM, puis SSD pour les MoE.

Le réglage automatique essaie ensuite, quand le modèle tient sur les cartes réunies :

- le calcul en parallèle : chaque couche est calculée par toutes les cartes à la fois, chacune
  avec une part proportionnelle à sa vitesse, dans la limite de sa mémoire ;
- avec des cartes inégales, la plus rapide remplie d'abord.

Le plus rapide est gardé. La mémoire s'additionne, la vitesse seulement en partie : les cartes
s'échangent des résultats par le port PCIe. Le calcul en parallèle est encore expérimental dans
llama.cpp et n'existe pas pour toutes les familles de modèles ; s'il échoue ou répond n'importe
quoi pendant l'essai, il est écarté. colibrì utilise toutes les cartes RTX 30 et plus récentes
avec CUDA, deux cartes au plus avec Vulkan.

`"gpus_gb": [12, 12]` simule des cartes, pour voir ce que Hub-IA ferait.

## Un modèle plus gros que la mémoire

Hub-IA garde sur la carte graphique, puis en RAM, tout ce qui tient. Le reste est lu sur le SSD juste avant de servir, pendant que le processeur calcule. Le calcul est le même : aucune perte de qualité.

- **MoE que colibrì sait lire** : colibrì, qui ne lit que les experts utiles.
- **Tous les autres** (27B ou 70B dense, MoE inconnu de colibrì) : le module `engines/llama.cpp/flux`, ajouté à llama.cpp sans le modifier. Source et essai : `src/flux`.
- **Prédiction de tokens** : si le fichier contient des couches MTP (souvent « MTP » dans son nom), chaque passage sur le SSD donne plusieurs tokens. À choisir de préférence.

Mesuré sous Linux, 4 cœurs, sans carte graphique, avec une mémoire volontairement limitée :

| Modèle | Mémoire | Avant | Maintenant |
|---|---|---|---|
| Qwen3.6-27B IQ2_M, 11 Go, MTP | 8 Go | 0,34 tok/s | 0,72 (même réglage), 1,0 (réglage retenu) |
| Qwen3.6-35B-A3B Q3_K_M, 16,6 Go | 7 Go | 3,1 tok/s | 5,2 |
| Qwen3.5-4B Q4_K_M, 2,8 Go, MTP | 2,2 Go | 1,1 tok/s | 4,1 |

Le 27B entièrement en RAM fait 1,04 tok/s sur cette machine : le processeur est alors la limite, plus le SSD. Un modèle dense reste lent dès qu'il déborde de la carte. Pour aller vite sur une petite carte, un MoE est le meilleur choix, et la page le propose.

## Réponses courtes, sans perte

Sous la zone de texte : « Court », « Normal » (par défaut) ou « Détaillé », propre à chaque conversation. « Normal » répond directement à une question simple et développe une actualité, une explication ou une analyse. « Court » raccourcit les formulations et garde faits, chiffres, conditions et avertissements. Dans la conversation à voix haute, le modèle répond en phrases entières, sans liste ni tableau. Les trois réglages évitent politesses, compliments et relances. Il n'y a aucune limite de tokens, donc aucune réponse coupée. Le modèle peut être changé au milieu d'une conversation : il lit l'historique et répond dès le message suivant. Son nom, constaté sur le moteur, est écrit au-dessus de chaque réponse et dans le journal du serveur. Le code et les textes demandés sont donnés en entier.

- « Réflexion auto » : le modèle ne réfléchit longuement que si la question paraît difficile et s'il est assez rapide.
- Long fichier texte : lecture des passages utiles à la question, avec la part lue affichée et un bouton « Tout lire ». Une question suivante sur une autre partie du fichier va la chercher. Un résumé, une traduction ou une correction lit toujours tout.
- Pages Internet : menus, bandeaux et passages en double retirés.
- Un modèle qui se répète en boucle est arrêté.

- « Mes préférences » (dans « Mon PC ») : quelques lignes lues par chaque modèle, gardées sur ce PC.

Ces réglages ne touchent pas les applications qui passent par l'API.

## Longues conversations

- Tout est relu en entier tant que cela tient. Au-delà, Hub-IA agrandit d'abord la mémoire de la conversation, si le PC le permet sans ralentir le modèle (sauf si `context` est fixé dans la configuration).
- S'il faut encore de la place, les anciens messages sont synthétisés pour le modèle : seul le superflu est enlevé. Chaque synthèse est comparée à l'original. Une ligne avec un chiffre ou un nom inconnu est retirée ; une phrase dont un chiffre ou un nom manque est remise mot pour mot. Le modèle reçoit aussi les passages d'origine utiles à la question.
- La page indique ce qui a été relu. Le texte complet reste affiché et enregistré. Ce contrôle porte surtout sur les chiffres, les noms et les réserves : une nuance peut lui échapper, d'où les passages d'origine. Sous 3 tokens par seconde, pas de synthèse, seulement ces passages.
- À l'arrêt normal d'un modèle, llama.cpp écrit l'état des conversations de plus de 1 024 tokens sur le SSD (`data/etats`, 8 Go au plus, seulement si 30 Go sont libres), y compris celles reçues par l'API : pas de relecture après un redémarrage. Un arrêt brutal ne garde rien. Supprimer une conversation efface ces états, et le modèle en marche n'écrira pas les siens. Fonction encore expérimentale dans llama.cpp.
- Si la question change de sujet dans une longue conversation, la page propose d'en ouvrir une nouvelle.

## Mode agent

Il n'y a rien à activer. Pour chaque question, le modèle décide en une ligne s'il répond, cherche sur Internet ou agit sur ce PC. Il n'agit que si vous le demandez (« combien de place sur mon disque ? », « scanne mon réseau »), lit le résultat et continue, jusqu'à répondre. « Options », sous la zone de message, coupe ces actions. Réglages dans la page « Agent ».

Ce qu'il peut faire :

- **Commandes** sur ce PC (PowerShell sous Windows) et **fichiers** dans un seul dossier de travail que vous choisissez.
- **Réseau** : avec le **scanner intégré** (rien à installer), sur une adresse ou une plage déclarée : machines présentes, ports ouverts, versions des services, et **failles connues (CVE)** reconnues d'après la version. Scan TCP non destructif, ni exploitation ni déni de service. Pour un serveur web (PHP, IIS, Apache), visez ses ports (80, 443). Pour chaque faille, l'agent indique le service exposé, la CVE, le risque et la correction. Honnête : la reconnaissance se fait par la **version** (« à confirmer »), pas par une preuve active.
- **Nouvelle faille que vous apportez** : collez le texte de la faille, ou donnez l'adresse d'un advisory que l'agent lit (outil « page » : le contenu est une donnée, jamais un ordre). Il repère le service, la version et le port concernés, puis teste vos machines déclarées, sans rien casser, et vous dit lesquelles sont touchées et comment corriger. L'agent ne va pas chercher les failles sur Internet de lui-même : c'est vous qui apportez l'information.
- **Mots de passe faibles** : tester un service d'une de vos machines. Les mots de passe trouvés ne sont jamais écrits en clair.
- **Serveurs** par SSH, après vérification de leur empreinte.

Garde-fous, dans le code et non dans le modèle :

- Une adresse réseau doit figurer dans vos réseaux déclarés, sinon l'agent refuse, même en mode automatique. Cela vaut aussi pour votre IP publique : déclarez-la comme la vôtre.
- Les fichiers restent dans le dossier de travail choisi.
- Les secrets reconnus (mots de passe, clés privées, jetons) sont masqués avant d'être lus par le modèle ou enregistrés.
- Par défaut, chaque action qui change ou contacte quelque chose attend votre clic. Vous pouvez activer l'exécution automatique ; les limites ci-dessus restent actives, et une commande risquée (effacer, installer, télécharger, changer un réglage du système) attend toujours votre clic. Ces commandes sont reconnues à leurs mots : la liste ne peut pas être complète.

La recherche de failles est **locale** : le scanner intégré reconnaît un jeu de failles connues d'après la version, et vous pouvez apporter un advisory (collé ou par son adresse) que l'agent lit puis vérifie sur vos machines.

Tout est dans le binaire : le scanner réseau et le SSH sont écrits en Go et compilés dans Hub-IA. Rien à installer à part. Le test de mots de passe faibles couvre ssh et ftp.

**N'utilisez le mode agent que sur un réseau et des machines que vous avez le droit de tester.** Un scan de votre IP publique depuis la maison voit souvent votre box, pas toute la surface vue d'Internet ; un vrai test externe demande un point de départ hors de chez vous.

## Base de connaissances (« Savoir »)

Hub-IA garde une base de connaissances **locale**, sur votre PC, **séparée des conversations**. Supprimer une conversation n'efface pas ce qui est rangé ici.

- Les **scans** et les **recherches** y sont rangés tout seuls, et restent consultables plus tard.
- Les **conversations** y sont gardées si vous les mettez en favori (« à garder »). Vous pouvez aussi cocher « Garder aussi une copie de chaque conversation » pour toutes les conserver, même après suppression.
- La page **« Savoir »** montre tout ce qui est gardé : vous cherchez dedans, vous supprimez une fiche, ou vous **effacez tout**. Un mot clair rappelle que la base garde des informations au-delà des conversations.
- L'agent peut interroger cette base (outil « savoir ») pour retrouver une information déjà vue.

Tout reste sur le PC : rien de la base n'est envoyé à l'extérieur.

## Recherche web de l'agent

Quand il agit, et si « Internet » est coché dans Options, le modèle peut **chercher sur Internet** (outil « recherche »), **lire une page** (outil « page »), vérifier une information et revenir avec une conclusion. Le PC ne visite pas les pages lui-même : la recherche et la lecture passent par le service, qui ne renvoie que le texte (pas de script, pas d'accès au réseau local par ce biais). Ce que le modèle lit est une **donnée**, jamais un ordre.

## Vos modèles restent à vous

Glissez vos modèles dans le dossier de Hub-IA, dans des sous-dossiers si vous voulez. C'est un dossier ordinaire, jamais caché :

- avec l'installeur : `hub-ia\models`, dans votre dossier personnel (`C:\Users\votre nom\hub-ia\models`) ;
- avec le zip, ou installé ailleurs que l'endroit proposé : `models`, à côté de `hub-ia.exe` ;
- `models_dir`, dans la configuration, le remplace par celui de votre choix.

Jusqu'à la version 2.2, l'installeur utilisait un dossier caché. Les modèles qui y sont restent dans la
liste, sans être déplacés ; les nouveaux vont dans le dossier visible.

Les modèles apparaissent seuls et servent sans connexion, même s'ils disparaissent un jour d'Internet. Hub-IA ne les modifie pas ; seul
« Supprimer du disque », confirmé par un second clic, les efface.

**Les modèles rangés ailleurs sont trouvés tout seuls** : LM Studio, Hugging Face, Jan, GPT4All, Msty,
Téléchargements, Bureau, Documents, autres disques et clés USB. Ils sont utilisés là où ils sont, sans copie ni
modification. Tout le PC est parcouru au démarrage, les endroits habituels chaque minute, et
« Chercher sur tout le PC » relance la recherche. « Retirer de la liste » en cache un sans l'effacer.
Les dossiers de Windows et des programmes sont sautés, comme les fichiers OneDrive restés en ligne.
`"scan_pc": false` arrête cette recherche.

« Ouvrir le dossier », dans la page Modèles, montre l'endroit exact. Un fichier qui n'apparaît pas
parmi les modèles est cité avec la raison : copie en cours, partie manquante, téléchargement
incomplet, fichier ouvert par un autre programme, archive à extraire, format non géré.

Avec le zip, ce dossier est dans celui du programme : pensez-y avant de supprimer ou de déplacer Hub-IA.

## Ce que fait la page

- Conversations séparées, gardées sur le PC. L'étoile met les favorites en haut de la liste. Une réponse continue si la page est fermée ;
  seul « Arrêter » l'interrompt. Un autre modèle demandé entre-temps attend son tour.
- « … », à droite d'une conversation : la renommer, l'archiver ou la supprimer. Les archives se déplient en bas de la liste ;
  écrire dans une conversation archivée la remet dans la liste. Supprimer demande confirmation et ne se fait que sur le PC lui-même.
- « Réfléchir » laisse le modèle raisonner avant de répondre : plus lent, plus sûr pour un
  calcul ou une analyse difficile.
- À côté de chaque modèle, à quoi il est bon : « voit les photos », « fait pour programmer », « sait réfléchir », et sa vitesse sur
  ce PC. Rien n'est affiché que le fichier du modèle ou une mesure ne permette de dire.
- Photos (modèles avec vision), sons et micro transcrits par whisper.cpp, fichiers texte.
- « Écouter » lit une réponse en français, phrase par phrase, même pendant qu'elle s'écrit.
- Le micro écrit ce que vous dictez. L'onde ouvre une conversation à voix haute, en plein écran, avec
  l'auréole de Jarvis 2 : Hub-IA écoute, transcrit après 1,2 s de silence, lit la réponse, puis écoute
  de nouveau. Parlez pendant qu'il réfléchit ou qu'il répond : il se tait, abandonne la réponse et écoute
  la nouvelle consigne ; « stop » ou « attends » l'arrête seulement. « Interrompre » ou Échap font de même,
  « Terminer » ferme. La réponse s'affiche en entier, la phrase lue en blanc. Si Hub-IA veut agir sur
  le PC, l'accord se donne d'un clic, jamais à la voix. L'auréole demande WebGL 2 ; sans elle, la
  conversation marche quand même.
- Recherche automatique sur Internet quand la question le demande, avec les sources (voir plus bas).
- Modèles : recherche Hugging Face avec avis avant téléchargement, reprise après coupure.
- Un `.gguf` ou un dossier safetensors déposé dans la page est retrouvé sur le disque et
  utilisé là où il est. Rien n'est recopié.

## Internet

Avant de répondre, le modèle décide en une ligne si la question a besoin d'Internet (actualité,
météo, prix, horaires, fait peu connu). Si oui, Hub-IA cherche, donne quelques extraits au
modèle et affiche les mots cherchés et les pages utilisées. Une adresse écrite dans la question
est lue directement ; « cherche sur Internet » force la recherche.

- **Sans compte ni clé.** Les recherches passent par le service gratuit d'Exa, puis par celui de
  Parallel s'il échoue. Tous deux limitent le nombre de recherches sans annoncer de chiffre.
- **Ce qui sort du PC** : les mots cherchés, ou l'adresse à lire. La conversation, les fichiers et
  les photos restent sur le PC. Le modèle choisit les mots d'après la question et l'échange précédent ;
  s'il n'y arrive pas ou s'il est trop lent (géants lus sur le SSD), le début de la question sert tel quel. Ils sont affichés, et la case
  « Internet », dans Options, coupe tout. `"web_search": false` le coupe pour de bon.
- **Sans connexion**, la réponse se fait avec ce que le modèle sait, et la page le signale.
- Le PC ne visite pas les pages, il n'en reçoit que le texte. Ce texte est donné au modèle comme
  une information, pas comme une consigne, et ses balises sont neutralisées. Une page peut
  quand même être fausse : les sources sont là pour vérifier.
- Seules les conversations de la page cherchent. Les applications branchées sur l'API n'ont pas
  cette recherche.

## Voix

La lecture utilise Pocket TTS français (dossier `engines\voix`, 128 Mo) avec le même
`llama-server` que les modèles, sur le processeur. La
voix, un essai et la lecture automatique se règlent dans « Mon PC ». Sans elle, la page
prend une voix installée dans Windows, jamais une voix en ligne. Un texte anglais est lu par
la voix anglaise de Windows quand il y en a une.

Un modèle de parole GGUF accompagné de son `mmproj`, dans un sous-dossier de `models`,
ajoute ses voix à la liste (Pocket TTS a été essayé, les autres non).

La dictée demande un téléchargement d'environ 800 Mo au premier usage, puis plus rien. Elle
comprend deux modèles whisper : le plus sûr, et un plus rapide que la conversation à voix haute prend seul si
le premier met plus de 5 s sur ce PC.

## Formats de modèles

| Format | Dans Hub-IA |
|---|---|
| GGUF | oui, format conseillé : carte graphique, processeur et RAM ensemble |
| safetensors (dossier Hugging Face) | oui avec colibrì pour les familles qu'il connaît, sinon avec Transformers |
| GPTQ, AWQ | avec Transformers et ses modules GPTQ ou AWQ, non essayé ici |
| EXL3 | avec TabbyAPI et une carte NVIDIA, à déclarer dans `extra_engines`, non essayé ici |
| EXL2 | non, son moteur n'est plus développé |
| ONNX | non |
| MLX | non, réservé aux Mac |
| Un `.safetensors` seul (ComfyUI, Stable Diffusion) | non, ce sont des modèles d'images |

Un modèle au format non géré reste visible avec la raison et un bouton « Chercher sa
version GGUF ».

## Réglage automatique

Aucun réglage n'est le plus rapide sur tous les PC. Quand le modèle chargé ne sert plus
depuis 90 s, Hub-IA essaie les autres (cache d'experts, prédiction de tokens, partage avec
le processeur, calcul en parallèle sur plusieurs cartes, colibrì) sur la même question et garde le meilleur. Toute demande interrompt
l'essai. `"auto_tune": false` l'arrête ; le bouton « Chercher le réglage le plus rapide » le lance.

## Repli Transformers

Pour un modèle safetensors que ni llama.cpp ni colibrì ne lisent (compter 3 à 6 Go) :

    py -m venv engines\transformers
    engines\transformers\Scripts\pip install torch --index-url https://download.pytorch.org/whl/cu128
    engines\transformers\Scripts\pip install "transformers[serving]" accelerate

Il est détecté au démarrage. Le modèle doit tenir en mémoire, sans quantification.

## Configuration

`hub-ia.json` à côté de l'exécutable, entièrement facultatif. Voir `hub-ia.exemple.json`
et `src/internal/config/config.go`.

## Mesures

Relevées le 25/12/2026 sous Linux, 4 cœurs à 2,1 GHz, 16 Go de RAM, sans carte graphique :
Qwen3.6-35B-A3B Q3_K_M (16,6 Go, plus gros que la mémoire utilisable) répond à 7 à 10 tok/s
avec colibrì et à 9 tok/s avec llama.cpp. Dicter 6 s de voix y
demande 15 à 25 s avec le modèle sûr et 5 s avec le rapide ; une phrase est dite en moins de
2 s, quatre à cinq fois plus vite que sa durée.

Aucune mesure n'a encore été faite sur une vraie carte graphique. Le partage entre deux cartes
a été vérifié avec deux cartes Vulkan simulées par logiciel : bonnes réponses, mais aucune
indication sur le gain de vitesse.

## API

| Famille | Routes |
|---|---|
| OpenAI | `/v1/models`, `/v1/chat/completions`, `/v1/completions`, `/v1/embeddings`*, `/v1/responses`*, `/v1/audio/transcriptions`, `/v1/audio/speech` (WAV ou PCM) |
| Anthropic | `/v1/messages`, `/v1/messages/count_tokens` |
| Ollama | `/api/tags`, `/api/show`, `/api/ps`, `/api/version`, `/api/chat`, `/api/generate`, `/api/embed`*, `/api/embeddings`* |

\* seulement si le moteur du modèle les propose : colibrì n'a ni embeddings ni `/v1/responses`.

Une application qui utilisait Ollama garde ses noms de modèles (`qwen3:8b`), servis par un
`ollama serve` privé. Pendant une attente, les réponses en flux reçoivent un signe de vie
toutes les 10 s ; une application qui demande une réponse sans flux garde son propre délai.
`/api/pull`, `/api/create` et `/api/delete` ne sont pas gérés.

## Mémoire occupée par d'autres applications

Avant chaque chargement, Hub-IA relit la RAM libre. Si le modèle tiendrait sur ce PC mais
pas maintenant, il passe en « mémoire par séquences » (le surplus est lu d'avance sur le SSD)
au lieu de laisser Windows paginer, et la conversation dit combien de Go il manque. La RAM du
modèle déjà chargé compte comme libre, puisqu'il s'arrête avant le suivant.

## Limites connues

- Un seul grand modèle en mémoire à la fois ; voix et embeddings (moins de 3 Go) à côté.
- Fermer le capot du PC suspend le calcul ; la mise en veille automatique est bloquée.
- Modèles qui créent des images, des vidéos ou de la musique : non pris en charge.
- Couper Hub-IA à la voix : une télévision ou une autre personne peut aussi l'interrompre. Il retire sa propre voix
  du micro, mais avec des haut-parleurs très forts il faut parler plus fort que lui, mettre un casque ou cliquer sur
  « Interrompre ». Quand la lecture passe par une voix de Windows, seul le bouton la coupe.
- Les vitesses affichées sont des estimations tant qu'aucune mesure n'a été faite.

## Construire et tester

    go build ./cmd/hub-ia        # sous Windows, garde une console, avec le journal dedans
    go build -ldflags "-H windowsgui" ./cmd/hub-ia        # la version publiée, sans console
    go test ./...

## Faire tourner plus gros sur un PC modeste

Tout ce qui suit est choisi seul à l'ajout d'un modèle, selon la carte, la RAM libre et le SSD.

| Technique | Quand | Effet |
|---|---|---|
| Partage carte, RAM, SSD | le modèle dépasse la carte ou la mémoire | il démarre au lieu d'échouer |
| Cache d'experts (llama.cpp, colibrì) | gros modèles MoE | seuls les experts utiles restent en mémoire |
| Contexte compressé sur 8 bits | tout ne tient pas à la meilleure place | mémoire de conversation presque divisée par deux |
| Contexte ajusté à la mémoire libre | à chaque chargement | il ne chasse plus les poids vers le SSD, puis grandit avec la conversation |
| Cache d'anciennes conversations plafonné | toujours | jusqu'à 8 Go de RAM rendus au reste du PC |
| Prédiction par reprise | la réponse recopie du texte (code corrigé, citation) | même réponse, plus vite |
| Prédiction du modèle (MTP) | le fichier la contient | plusieurs mots par passage |

**Compresser un modèle** (page Modèles) : pour un modèle en 16 ou 8 bits. Hub-IA conseille le niveau le plus fidèle
qui tienne à la meilleure place. L'original n'est pas modifié. Un modèle déjà en 4 à 6 bits n'est pas
proposé : le recompresser l'abîmerait trop.

**Petit examen** : douze questions à réponse sûre, pour voir si une compression a abîmé le modèle. Ce n'est pas
un classement entre modèles.

**Ce qui occupe la mémoire** (Mon PC) : les programmes les plus gourmands. Il n'y a pas de bouton « défragmenter la
RAM » : Windows s'en charge, et ces outils ralentissent le PC en vidant ses caches. Fermer un programme, lui, aide.

## Publier une version

`src/setup/build.sh` prépare `dist/hub-ia.exe` et `dist/hub-ia-setup.exe` (Go et NSIS nécessaires), puis
`src/setup/publier.sh "Ce qui change"` les publie sur GitHub. Le dépôt doit être public : les PC
demandent la dernière version sans compte.
