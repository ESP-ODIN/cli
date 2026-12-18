# ODIN CLI

Package manager d'agents IA.

---

## Installation

```sh
make install
```

Compile `odin` dans `~/.local/bin`, qui doit être dans ton `$PATH`. À relancer après chaque `git pull`.

---

## Commandes

### `odin search [mot-clé]`
Recherche des agents dans le registry (`GET /api/v1/packages/search?q=`), par nom ou description. Sans mot-clé, liste tout le catalogue (`GET /api/v1/catalog/agents`). Chaque agent affiche sa dernière version publiée, ou `aucune version publiée` s'il n'est pas encore installable. Les agents déjà installés sont marqués `✓ installé`, les choix officiels `★ officiel`.

```sh
odin search
odin search changelog
```

### `odin install <nom>`
Installe un agent depuis le registry : télécharge l'archive du **commit publié**, vérifie que son **sha256** est celui enregistré par le registry (sinon l'install est refusée), n'en extrait que le dossier de l'agent (agents dans un monorepo, champ `subdir`), **affiche les permissions qu'il demande et attend ton accord**, demande les clés API requises, puis construit son image isolée (si Docker tourne ; sinon au premier `run`). Refuser ne modifie rien.

```sh
odin install commit-helper
odin install -y commit-helper   # accepte les permissions sans confirmation (CI, scripts)
odin install --force commit-helper   # réinstalle même si la version publiée est déjà en place
```

Si l'agent est déjà installé avec le même code publié (même sha256), odin le dit et ne touche à rien. Sinon il annonce ce qu'il remplace (mise à jour `0.1.0 → 0.2.0`, installation incomplète ou faite par une ancienne version d'odin), avant les permissions.

**Option** : installer directement depuis un repo GitHub (bypass registry). Le code vient alors de la branche par défaut, sans empreinte à vérifier : à réserver au développement d'un agent.

```sh
odin install mon-agent --repo owner/repo
odin install doc-sync --repo ESP-ODIN/agents-test/doc-sync   # agent dans un sous-dossier
```

### `odin list` (alias `ls`)
Affiche les agents déjà installés sur ta machine (triés par nom), à partir de `~/.odin/registry.json`.

```sh
odin list
```

### `odin run <nom> [args...]`
Exécute un agent installé **dans son bac à sable** (conteneur Docker construit par odin), depuis ton répertoire de travail courant. Voir [Isolation des agents](#isolation-des-agents).

- Tout ce qui suit le nom de l'agent (y compris les flags) est transmis tel quel à l'agent.
- Le travail de l'agent s'affiche **dans l'encadré orange du bac à sable** : ce qu'il peut atteindre, puis en direct sa progression (tout ce qu'il écrit sur **stderr** : étapes, commandes, réflexions), puis la fin de session. odin vérifie auprès de Docker que le conteneur a bien été supprimé avant de fermer l'encadré.
- Son **résultat** (tout ce qu'il écrit sur **stdout**) s'affiche ensuite, hors de l'encadré, sous `── résultat de <agent> ──`.
- Auteurs d'agents : écrivez la progression sur stderr (`print(..., file=sys.stderr)`, `console.error`) et la réponse sur stdout. Le run se fait sans TTY pour garder les deux flux séparés : stdin est transmis, mais un agent qui pose des questions à l'utilisateur n'est pas encore supporté.
- Le code de sortie de l'agent est propagé (`odin run ... && ...` fonctionne).
- Seules les clés déclarées dans `requires` sont transmises, et uniquement depuis `~/.odin/keys.json` (jamais depuis les variables du shell) ; s'il en manque une, le run est refusé.
- Le run est refusé depuis un dossier trop large ou sensible (`/`, le home ou un de ses parents, `~/.ssh`, `~/.odin`…) : place-toi dans le dossier du projet.
- Si l'agent déclare `llm = true`, le LLM configuré avec `odin config llm` lui est injecté (voir [LLM des agents](#llm-des-agents)).
- Sans Docker, le run est refusé : il n'y a pas de repli silencieux hors du bac à sable.
- `--dry-run` fait toutes les vérifications d'un vrai run (manifest, secrets, LLM joignable, Docker, dossier courant) puis affiche le bac à sable et la commande, **sans rien exécuter** : pas de conteneur, pas de build d'image, pas d'appel au LLM. Code de sortie 1 si le vrai run serait refusé. Placé après le nom, `--dry-run` est transmis à l'agent, qui s'exécute (odin le signale).
- `--max-tokens N` et `--max-cost X` plafonnent la consommation LLM de ce run (voir [Plafond LLM](#plafond-llm)).
- Les flags d'odin se placent **avant** le nom de l'agent. `--unsafe-native` exécute l'agent directement sur la machine, sans isolation (débogage uniquement ; les dépendances de l'agent doivent alors être installées à la main).

```sh
odin run commit-helper
odin run --dry-run commit-helper            # simulation : rien n'est exécuté
odin run commit-helper --un-flag            # flag transmis à l'agent
odin run --unsafe-native changelog-agent    # débogage : hors bac à sable
```

### `odin config llm`
Choisit le LLM fourni aux agents qui déclarent `llm = true` : **Ollama** (local, gratuit, sans quota) ou **OpenRouter** (cloud, clé API). Interactif par défaut ; la config est stockée dans `~/.odin/config.json`, la clé OpenRouter dans `~/.odin/keys.json`.

```sh
odin config llm                                       # interactif
odin config llm --provider ollama --model qwen3:8b    # sans prompt
odin config llm --provider openrouter --model openrouter/auto
odin config show                                      # config + état (Ollama joignable, modèle présent…)
```

### `odin config budget`
Plafonne ce que **chaque run** peut consommer en LLM (voir [Plafond LLM](#plafond-llm)). `0` retire un plafond.

```sh
odin config budget                        # menu interactif
odin config budget --max-tokens 50000
odin config budget --max-cost 0.50        # dollars, via OpenRouter
odin run --max-tokens 10000 doc-sync      # pour un seul run
```

### `odin version`
Affiche la version du CLI.

```sh
odin version
```

---

## Comment ça marche

```
odin install commit-helper
  → appel backend : GET /agents/commit-helper
  → récupère le champ "repo" (ex: ESP-ODIN/commit-helper)
  → fetch odin.toml depuis GitHub (raw)
  → clone le repo (à côté, tant que l'utilisateur n'a pas accepté)
  → affiche les permissions demandées → accord de l'utilisateur
  → installe dans ~/.odin/agents/commit-helper/
  → demande les clés API manquantes → stockées dans ~/.odin/keys.json
  → construit l'image isolée odin-agent/commit-helper:<hash>

odin run commit-helper
  → lit le manifest de l'agent (entrypoint, permissions, secrets, LLM)
  → vérifie le LLM, Docker, et (re)construit l'image si le code a changé
  → affiche le bac à sable : fichiers, réseau, secrets, limites
  → lance le conteneur sur le cwd de l'utilisateur, en streamant stdin/stdout/stderr
  → supprime le conteneur à la fin
```

**Résolution de l'entrypoint à l'install** (`GET /api/v1/packages/{name}/{version}`) :
1. `version.manifest_toml` s'il est fourni par le backend ;
2. sinon `odin.toml` / `manifest.toml` du repo GitHub pointé par `version.repo_link` ;
3. sinon l'agent est installé sans entrypoint et `odin run` explique qu'il faut un manifest.

**Fichiers locaux :**
- `~/.odin/registry.json` — agents installés
- `~/.odin/agents/<nom>/` — fichiers de chaque agent
- `~/.odin/keys.json` — clés API (permissions 600)

---

## Format d'un agent (`odin.toml`)

Chaque agent expose un fichier `odin.toml` à la racine de son repo GitHub :

```toml
name        = "commit-helper"     # [a-z0-9._-], 64 caractères max
version     = "1.0.0"
description = "Génère des messages de commit à partir du git diff"
entrypoint  = "python agent.py"   # relatif au repo de l'agent
language    = "python"             # image de base : python ou node (déduit de requirements.txt / package.json si absent)
requires    = ["OPENAI_API_KEY"]   # seuls secrets transmis à l'agent (noms réservés refusés : PATH, DOCKER_*, ODIN_*…)
llm         = true                 # optionnel : demande à odin d'injecter un LLM
permissions = ["read_files", "write_files", "internet"]   # tout le reste est refusé
```

Un `Dockerfile` présent dans le repo de l'agent est **ignoré** : l'image est toujours construite par odin.

## Isolation des agents

Chaque agent tourne dans un conteneur Docker construit et configuré par odin. Il n'obtient que ce que son manifest demande, et que l'utilisateur a accepté à l'install.

**Permissions** (`permissions` du manifest) :

| Permission | Effet dans le conteneur | Sans elle |
|---|---|---|
| `read_files` | dossier courant monté en lecture seule | aucun fichier de l'utilisateur visible |
| `write_files` | dossier courant monté en lecture-écriture, sauf `.git` et le dossier de hooks (`core.hooksPath`) qui restent en lecture seule | — |
| `internet` | réseau ouvert | réseau coupé (`--network none`)… |
| `execute_code` | informative : l'agent lance des commandes (git, scripts), toujours dans son conteneur | — |

…sauf si l'agent déclare `llm = true` : le réseau reste alors ouvert pour joindre le LLM (le restreindre au seul LLM est prévu, l'écran du run le signale). Une permission inconnue n'accorde rien et est signalée.

**Toujours appliqué :** aucune capability Linux (`--cap-drop ALL`), `no-new-privileges`, système de fichiers en lecture seule (seul `/tmp` est inscriptible), 2 CPU / 2 Go RAM / 256 processus max, uid/gid de l'utilisateur (les fichiers écrits lui appartiennent), conteneur supprimé à la fin du run.

**Image :** `odin-agent/<nom>:<hash>`, depuis `python:3.12-slim` ou `node:22-slim` + git + les dépendances de l'agent (`requirements.txt` / `package.json`). Le hash couvre le code et les dépendances : l'image est reconstruite automatiquement quand ils changent, réutilisée sinon. `.git`, `.env`, venv et `node_modules` n'entrent jamais dans l'image. `odin uninstall` supprime l'image et les fichiers de l'agent.

**Secrets :** seules les clés de `requires` sont transmises (la clé OpenRouter, elle, reste chez odin), et uniquement depuis `~/.odin/keys.json`, par nom (`-e NOM`) : leurs valeurs n'apparaissent pas dans la liste des processus. Les autres clés de `keys.json` et les variables du shell restent sur la machine.

**Modèle de menace, protections et risques restants :** voir [SECURITY.md](SECURITY.md).

**Accès au LLM :** l'agent passe par un relais qu'odin ouvre sur ta machine le temps du run, joint depuis le conteneur via `host.docker.internal` (sous Linux, `--add-host host.docker.internal:host-gateway` est ajouté et le relais écoute sur la passerelle du réseau Docker).

**Dans le conteneur :** le dossier courant est monté au même chemin (les chemins passés en argument restent valides) et sert de répertoire de travail ; le code de l'agent est dans `/agent` (`ODIN_AGENT_DIR`) ; `ODIN_RUNTIME=docker`.

## LLM des agents

Un agent qui déclare `llm = true` ne choisit pas son modèle : `odin run` lui fournit un endpoint **compatible OpenAI** via ces variables :

| Variable | Valeur |
|---|---|
| `ODIN_LLM_PROVIDER` | `ollama` ou `openrouter` |
| `ODIN_LLM_BASE_URL` | adresse du relais d'odin, ex. `http://host.docker.internal:53412/v1` |
| `ODIN_LLM_API_KEY` | jeton à usage unique, valable le temps du run (jamais la clé OpenRouter) |
| `ODIN_LLM_MODEL` | ex. `qwen3:8b`, `openrouter/auto` |

Le relais accepte `/chat/completions`, `/completions`, `/embeddings` et `/models`, les seuls dont odin sait compter la consommation.

Côté agent (Python) :

```python
import os
from openai import OpenAI

client = OpenAI(base_url=os.environ["ODIN_LLM_BASE_URL"], api_key=os.environ["ODIN_LLM_API_KEY"])
resp = client.chat.completions.create(
    model=os.environ["ODIN_LLM_MODEL"],
    messages=[{"role": "user", "content": "Bonjour"}],
)
print(resp.choices[0].message.content)
```

### Plafond LLM

odin compte les tokens et le coût de chaque appel et l'affiche en fin de run. Avec un plafond (`odin config budget`, ou `--max-tokens` / `--max-cost` pour un run) :

- au plafond, les appels suivants sont refusés (erreur HTTP 402 `budget_exceeded`) et odin signale que le résultat peut être incomplet ; l'agent n'est pas tué, il peut rendre ce qu'il a ;
- **tokens** : la longueur de chaque réponse est aussi limitée à ce qu'il reste. La taille du prompt est estimée avant l'appel (~4 octets par token) : un léger dépassement reste possible ;
- **coût** : c'est celui qu'annonce OpenRouter après chaque appel ; l'appel qui franchit le plafond est donc payé en entier. Si un coût manque, odin refuse la suite plutôt que de deviner. Sans effet avec Ollama, gratuit.

Seul le LLM fourni par odin est compté : un agent qui appelle un autre service avec sa propre clé (`requires`) n'est pas plafonné.

**Résolution à chaque run :** le fournisseur configuré est essayé en premier, l'autre sert de secours s'il est utilisable (avec un avertissement). Ollama est utilisable s'il répond et que le modèle est téléchargé ; OpenRouter, si une clé `OPENROUTER_API_KEY` est enregistrée ou exportée. Sinon le run est refusé avec la commande à lancer (`ollama serve`, `ollama pull <modèle>`, `odin config llm`).

**Démarrage rapide en local :**

```sh
brew install ollama        # ou https://ollama.com/download
ollama serve               # si pas déjà lancé
ollama pull qwen3:8b       # ~5 Go, une fois ; qwen3:4b pour 8 Go de RAM
odin config llm --provider ollama --model qwen3:8b
```

---

## Dev

```sh
go run .     # lancer directement
make run     # équivalent
make test
make vet
make fmt
```

**Docker (hot-reload) :**

```sh
make docker-build
make docker-dev   # monte le source, rebuild à chaque modif .go
```

---

## CI/CD

Chaque pull request est vérifiée automatiquement par GitHub Actions
(`.github/workflows/ci.yml`) :

- **lint** : `golangci-lint` (config commune à tous les repos Go dans `.golangci.yml`) ;
- **test** : `go build`, `go vet` et tous les tests unitaires (`go test -race`).

Le merge dans `main` n'est possible que si ces checks sont verts. En local :
`make lint`, `make test`, et `make hooks` (une fois) pour que chaque `git push` lance
les mêmes contrôles. Détails dans [docs/PIPELINE.md](docs/PIPELINE.md).

## Récents changements

### Gestion des clés API (`internal/keys.go`)
Les clés API sont isolées dans `~/.odin/keys.json` (séparées du registry). Lors d'un `install`, l'agent déclare ses dépendances via `requires` dans `odin.toml` — le CLI demande uniquement les clés manquantes. Seules celles que l'agent déclare lui sont transmises à chaque `run`.

### Installation depuis le registry (`internal/registry.go`, `internal/archive.go`)
`odin install <nom>` lit la version dans le registry (`GET /api/v1/packages/<nom>/<version>`) : lien vers l'archive d'un commit GitHub (`repo_link`), son `sha256`, son manifest et le sous-dossier de l'agent (`subdir`). Le CLI télécharge l'archive, refuse toute archive dont l'empreinte diffère, puis n'extrait que les fichiers et dossiers du sous-dossier (liens ignorés, chemins sortant du dossier refusés, 100 Mo max). Git n'est plus nécessaire pour installer un agent.

### Exécution isolée depuis le cwd (`cmd/run.go`, `cmd/sandbox.go`, `internal/docker.go`)
`odin run` lance l'agent dans son conteneur avec le répertoire courant de l'utilisateur monté selon ses permissions, ce qui permet à l'agent de lire (ou modifier) le repo git de l'utilisateur et rien d'autre.

---

## Registry

Le CLI parle au backend `marketplace` (repo `ESP-ODIN/marketplace`), par défaut sur `http://localhost:8081` : lance-le avec `make run` dans ce repo (il lui faut le `DATABASE_URL` de la base Neon dans son `.env`).

Pour viser un autre registry sans recompiler :

```sh
ODIN_REGISTRY_URL=https://registry.exemple.dev odin search
```

L'adresse par défaut peut aussi être fixée à la compilation : `-ldflags "-X github.com/ESP-ODIN/cli/internal.RegistryURL=https://..."`.
