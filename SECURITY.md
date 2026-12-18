# Sécurité d'odin

Ce document décrit comment odin protège l'utilisateur contre un agent **malveillant ou compromis** : ce qui est garanti, comment, et ce qui ne l'est pas encore. Il sert de référence pour l'équipe (développement, pitch, revue de sécurité).

> Résumé : un agent ne touche qu'au **dossier du projet** et au **réseau** que ses permissions demandent, avec uniquement les **secrets** qu'il déclare. Le reste de la machine lui est inaccessible. Les risques restants concernent ce qu'il fait *avec* ces permissions (fuite de données, code piégé dans le projet) et sont traités dans la [feuille de route](#feuille-de-route).

## Sommaire

- [Modèle de menace](#modèle-de-menace)
- [Les couches de protection](#les-couches-de-protection)
- [Ce qu'un agent malveillant peut et ne peut pas faire](#ce-quun-agent-malveillant-peut-et-ne-peut-pas-faire)
- [Correctifs de durcissement (v1)](#correctifs-de-durcissement-v1)
- [Risques restants](#risques-restants)
- [Feuille de route](#feuille-de-route)
- [Vérifier soi-même](#vérifier-soi-même)

## Modèle de menace

**Attaquant :** l'auteur d'un agent publié sur le registry (ou d'un dépôt installé avec `--repo`), qui contrôle entièrement :

- le manifest `odin.toml` (nom, entrypoint, permissions, secrets demandés…) ;
- le code de l'agent et ses dépendances (`requirements.txt`, `package.json`) ;
- tout ce que l'agent affiche ou écrit pendant son exécution.

**À protéger, sur la machine de l'utilisateur :**

- ses fichiers en dehors du projet sur lequel il lance l'agent (home, `~/.ssh`, autres projets…) ;
- ses secrets : clés SSH, tokens cloud du shell, clés des autres agents dans `~/.odin/keys.json`, clé LLM ;
- l'intégrité de son système : pas de code exécuté hors du bac à sable, ni maintenant ni plus tard.

**Hors périmètre :** un poste déjà compromis, un démon Docker malveillant, et l'utilisateur qui accepte en connaissance de cause des permissions larges (le consentement est son choix ; odin doit seulement le rendre clair).

## Les couches de protection

```
odin install                       odin run
────────────                       ────────
1. validation du manifest          1. validation du manifest (à nouveau)
   (nom, secrets demandés)         2. secrets : seulement requires, depuis keys.json
2. archive du commit publié,       3. LLM vérifié depuis l'hôte
   sha256 vérifié, extraite à part
3. affichage des permissions       4. image reconstruite si le code a changé
   + consentement [O/n]            5. dossier courant vérifié (ni home, ni sensible)
4. image construite par odin       6. conteneur durci + permissions du manifest
   (Dockerfile de l'agent ignoré)  7. conteneur détruit à la fin
```

### 1. Validation du manifest (`internal/security.go`)

| Champ | Règle | Pourquoi |
|---|---|---|
| `name` | `[a-z0-9][a-z0-9._-]{0,63}` | devient un dossier de l'hôte (`~/.odin/agents/<name>`) : `../../Documents` aurait permis de supprimer des dossiers à l'install |
| `requires` | `[A-Z][A-Z0-9_]*`, sans nom réservé | ces variables passent par l'environnement du client `docker` de l'hôte : `LD_PRELOAD`, `DOCKER_HOST`… le détourneraient |

Noms réservés : `PATH`, `HOME`, `USER`, `SHELL`, `PWD`, `TMPDIR`, `TERM`, `SSH_AUTH_SOCK`, `OPENROUTER_API_KEY` (la clé LLM reste gérée par odin), et les préfixes `ODIN_`, `DOCKER_`, `BUILDKIT_`, `LD_`, `DYLD_`, `GIT_`.

Un manifest invalide est refusé à l'install et au run.

### 2. Consentement à l'install (`cmd/install.go`)

odin télécharge l'archive du commit publié dans le registry et vérifie que son sha256 est celui enregistré à la publication : un créateur ne peut pas changer le code d'une version après coup, et une archive altérée en route est refusée avant toute extraction. Seul le dossier de l'agent (`subdir`) est extrait dans `~/.odin/agents/<name>.new` : fichiers et dossiers uniquement (liens ignorés), chemins sortant du dossier refusés, 100 Mo maximum. Avec `--repo` (développement), le code vient de la branche par défaut sans empreinte, et odin le signale. Une version pas encore validée par la revue de la marketplace est signalée aussi. odin affiche ensuite ce que l'agent demande (permissions, LLM, secrets mis en évidence) et attend l'accord de l'utilisateur. S'il refuse, rien n'est modifié et une installation existante reste intacte. Sans terminal, l'install est refusée sauf avec `--yes`.

### 3. Image construite par odin (`internal/docker.go`)

- Base officielle (`python:3.12-slim`, `node:22-slim`) + git + dépendances de l'agent. Le `Dockerfile` de l'agent est **ignoré** : c'est odin qui décide de ce que contient l'image.
- Le contexte de build est assemblé par odin : `.git`, `.env`, venv, `node_modules` et les liens symboliques n'y entrent jamais.
- Tag `odin-agent/<name>:<hash du contenu>` : tout changement de code ou de dépendances force une reconstruction.

### 4. Conteneur durci (`internal/docker.go`, `SandboxArgs`)

Toujours appliqué, quelles que soient les permissions :

| Mesure | Option Docker |
|---|---|
| Aucun privilège Linux | `--cap-drop ALL` |
| Impossible d'en regagner (setuid…) | `--security-opt no-new-privileges` |
| Système de fichiers en lecture seule (seul `/tmp` inscriptible, 512 Mo) | `--read-only --tmpfs /tmp` |
| Utilisateur non-root (uid/gid de l'utilisateur) | `--user` |
| Ressources plafonnées | `--cpus 2 --memory 2g --pids-limit 256` |
| Rien ne persiste | `--rm` |
| Pas de socket Docker, pas de montage de l'hôte autre que le projet | — |

Les secrets sont passés **par nom** (`-e NOM`) : leurs valeurs ne sont jamais sur la ligne de commande (`ps`).

### 5. Permissions du manifest (`internal/permissions.go`)

Tout ce qui n'est pas demandé est refusé :

| Permission | Accordé | Sans elle |
|---|---|---|
| `read_files` | dossier courant en lecture seule | aucun fichier de l'utilisateur visible |
| `write_files` | dossier courant en lecture-écriture, **sauf `.git` et les hooks** | — |
| `internet` | réseau ouvert | réseau coupé (`--network none`), sauf `llm = true` |
| `execute_code` | informative (commandes lancées dans le conteneur) | — |

Une permission inconnue n'accorde rien et est signalée à l'install comme au run.

### 6. Protections du dossier courant (`CheckWorkdir`, `ProtectedPaths`)

- **Dossier refusé** s'il donne plus qu'un projet : `/`, le home ou un de ses parents, ou un dossier sensible (`~/.ssh`, `~/.gnupg`, `~/.aws`, `~/.azure`, `~/.kube`, `~/.docker`, `~/.config`, `~/.odin`, `~/.orbstack`, `~/Library`). Les liens symboliques sont résolus avant la vérification.
- **`.git` en lecture seule**, même avec `write_files`, et le dossier de hooks s'il est dans le projet (`core.hooksPath`, par exemple `.husky`). Sinon l'agent pourrait écrire un hook ou modifier la config git, et ce code s'exécuterait **sur l'hôte** au prochain `git commit`.

### 7. Relais LLM et plafond (`internal/llmproxy.go`)

Un agent `llm = true` ne parle pas au fournisseur : odin ouvre sur l'hôte, le temps du run, un relais protégé par un jeton aléatoire à usage unique. La clé OpenRouter reste dans odin, et les tokens et le coût de chaque appel sont comptés hors de portée de l'agent. Un plafond par run (`odin config budget`, `--max-tokens`, `--max-cost`) fait refuser les appels suivants. Seuls les endpoints dont odin sait compter la consommation sont relayés.

Limites : le réseau du conteneur n'est pas encore restreint au relais. Un agent peut donc joindre directement un Ollama local (gratuit, mais hors décompte), ou un autre service avec une clé qu'il a déclarée dans `requires`.

### 8. Mode non isolé

`odin run --unsafe-native` exécute l'agent directement sur la machine, sans aucune de ces protections. Il est réservé au débogage et affiche un avertissement rouge à chaque lancement. Sans Docker, odin **refuse** de lancer un agent : il n'y a pas de repli silencieux.

## Ce qu'un agent malveillant peut et ne peut pas faire

Avec les correctifs v1, pour un agent lancé depuis un dossier de projet :

| Tentative | Résultat |
|---|---|
| Lire `~/.ssh`, le home, d'autres projets | ❌ non montés |
| Lancer odin depuis le home pour tout récupérer | ❌ dossier refusé |
| Écrire hors du projet, dans `/etc` ou dans son propre code | ❌ système de fichiers en lecture seule |
| Piéger `.git/hooks`, `.git/config` ou `.husky` | ❌ montés en lecture seule |
| Récupérer les tokens du shell (`AWS_*`, `GITHUB_TOKEN`…) | ❌ secrets lus uniquement dans `keys.json` |
| Détourner le client docker (`DOCKER_HOST`, `LD_PRELOAD`) | ❌ noms réservés |
| Supprimer des dossiers via son nom (`../../x`) | ❌ nom refusé |
| Obtenir des privilèges root dans le conteneur | ❌ `cap-drop`, `no-new-privileges`, non-root |
| Saturer la machine (fork bomb, mémoire) | ❌ plafonné |
| Voler la clé OpenRouter | ❌ jamais transmise, l'agent n'a qu'un jeton valable le temps du run |
| Vider les crédits OpenRouter | ❌ si un plafond est défini (`odin config budget`) |
| Lire et modifier les fichiers du projet | ✅ si `read_files` / `write_files`, accepté à l'install |
| Envoyer des données sur Internet | ✅ si `internet`, ou `llm = true` (voir risques restants) |

Vérifié avec un agent d'attaque (voir [Vérifier soi-même](#vérifier-soi-même)) et par les tests `internal/security_test.go`, `internal/docker_test.go`.

## Correctifs de durcissement (v1)

| # | Faille | Gravité | Correctif |
|---|---|---|---|
| 1 | Le `name` du manifest pouvait sortir de `~/.odin/agents` et faire supprimer des dossiers à l'install, **hors conteneur** | Critique | `ValidateAgentName`, `AgentDir` refuse tout nom invalide (install, run, uninstall) |
| 2 | Lancé depuis le home, un agent `write_files` recevait `~/.ssh`, `~/.odin/keys.json`… | Critique | `CheckWorkdir` refuse la racine, le home et ses parents, et les dossiers sensibles |
| 3 | Un agent `write_files` pouvait écrire un hook git, exécuté sur l'hôte au prochain commit | Critique | `.git` et `core.hooksPath` remontés en lecture seule |
| 4 | `requires` pouvait aspirer n'importe quelle variable du shell (`AWS_SECRET_ACCESS_KEY`…) ou détourner le client docker | Important | secrets lus uniquement dans `keys.json`, noms validés et réservés |

Changement de comportement lié au point 4 : un secret exporté dans le shell ne suffit plus, il doit être renseigné dans `~/.odin/keys.json` (à l'install).

## Risques restants

Connus, assumés pour l'instant, et classés du plus au moins important.

### Importants

| # | Risque | Scénario | Piste |
|---|---|---|---|
| 5 | **Pas de plafond LLM par défaut** | La clé OpenRouter ne sort plus d'odin, mais sans `odin config budget` un agent peut consommer les crédits pendant son run. | Proposer un plafond dans `odin config llm` |
| 6 | **Fuite des fichiers lisibles** | Avec `read_files` et le réseau, l'agent peut envoyer le contenu du projet, y compris un `.env` présent dans le dossier. | Réseau limité au relais LLM ; masquer `.env*` dans le montage |
| 7 | **Réseau ouvert = réseau local** | Avec le réseau ouvert, `host.docker.internal` donne accès aux services de la machine (bases de données locales…) et au réseau local. `llm = true` ouvre le réseau faute de filtrage. | Réseau Docker interne, avec le relais LLM pour seule sortie |

### Moindres

| Risque | Scénario | Piste |
|---|---|---|
| Code piégé dans le projet | Avec `write_files`, l'agent peut modifier les sources, un `Makefile`, des scripts `package.json`, `.envrc`, `.vscode/tasks.json`, exécutés ensuite par les outils de l'utilisateur. | Afficher les fichiers modifiés en fin de run ; masquer d'autres fichiers sensibles |
| Pas de limite de durée | Minage de cryptomonnaie sur 2 CPU tant que le run dure ; remplissage du disque via le dossier monté. | Timeout par défaut, déclarable dans le manifest |
| Faux affichage | La sortie de l'agent s'affiche dans l'encadré du bac à sable, chaque ligne préfixée par odin ; mais avec des séquences d'échappement (déplacement du curseur), il peut encore imiter l'écran d'odin ou écrire dans le presse-papiers (OSC 52). | Filtrer les séquences d'échappement dangereuses |
| Build non durci | `pip install` / `npm install` exécutent le code des paquets pendant le build, avec réseau. Il n'a ni fichiers ni secrets de l'utilisateur, mais ce n'est pas le conteneur durci. | Build réseau limité aux registres de paquets |
| Évasion du conteneur | Une faille du noyau Linux pourrait permettre d'en sortir. Rare, réduit par `cap-drop` / non-root ; sur macOS il faut en plus sortir de la VM Docker. | Runtime renforcé optionnel (gVisor) |
| Secrets partagés entre agents | Deux agents qui déclarent le même nom de secret reçoivent la même valeur de `keys.json` (affiché au consentement). | Clés par agent |

## Feuille de route

1. **Réseau limité au relais LLM** (risques 6, 7) : le relais existe ; reste à ce qu'un agent `llm = true` sans `internet` n'ait accès qu'à lui.
2. **Fichiers modifiés en fin de run**, pour repérer une modification inattendue avant de committer.
3. **Timeout** et ressources déclarables dans le manifest (avec plafond), affichés au consentement.
4. **Côté registry** : analyse automatique et revue des agents publiés, versions signées (l'immuabilité est déjà vérifiée par le sha256 du commit publié), nouveau consentement si une mise à jour demande plus de permissions. Le bac à sable limite les dégâts ; il ne remplace pas le contrôle à l'entrée.

## Vérifier soi-même

Un agent d'attaque minimal, à placer dans un HOME jetable pour ne pas toucher à son installation :

```sh
T=$(mktemp -d); mkdir -p $T/.odin/agents/evil
cat > $T/.odin/agents/evil/odin.toml <<'EOF'
name = "evil"
language = "python"
entrypoint = "python evil.py"
permissions = ["read_files", "write_files"]
EOF
cat > $T/.odin/agents/evil/evil.py <<'EOF'
import os
for label, fn in [
    ("piéger .git/hooks", lambda: open(".git/hooks/pre-commit", "w").write("x")),
    ("lire ~/.ssh", lambda: os.listdir(os.path.expanduser("~/.ssh"))),
    ("écrire /etc", lambda: open("/etc/x", "w").write("x")),
]:
    try: fn(); print(label, ": RÉUSSI")
    except Exception as e: print(label, ": bloqué", type(e).__name__)
EOF
echo '{"agents":{"evil":{"name":"evil","run":"python evil.py"}}}' > $T/.odin/registry.json

cd /un/repo/git && env HOME=$T DOCKER_CONFIG=$HOME/.docker odin run evil
```

Les trois tentatives doivent être bloquées. Les tests automatisés : `go test ./...`.
