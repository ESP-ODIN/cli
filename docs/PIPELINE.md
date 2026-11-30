# Pipeline CI/CD

Chaque changement doit passer le **lint**, `go vet`, le **build** et **100 % des
tests unitaires** avant d'arriver sur `main`. Ces contrôles tournent à deux endroits :

| Où | Fichier | Quand | Ce que ça bloque |
| --- | --- | --- | --- |
| GitHub Actions | `.github/workflows/ci.yml` | chaque pull request, chaque push sur `main` | le merge dans `main` (avec la protection de branche, voir plus bas) |
| En local (optionnel) | `.githooks/pre-push` | avant chaque `git push` | le push |

Le format des messages de commit est vérifié à part par `commitlint.yml`
(convention `type: description`, ex. `feat: ...`, `fix: ...`).

## Workflow GitHub Actions (`ci.yml`)

Deux jobs en parallèle sur `ubuntu-latest`, avec la version de Go lue dans `go.mod` :

| Job | Ce qu'il lance |
| --- | --- |
| `lint` | `golangci-lint run ./...` (config dans `.golangci.yml`) |
| `test` | `go build ./...`, `go vet ./...`, `go test -race -count=1 ./...` |

Le résultat s'affiche en bas de chaque pull request ; les logs sont dans l'onglet
**Actions** du repo.

## Linter (`.golangci.yml`)

golangci-lint v2 avec les linters `standard` (`errcheck`, `govet`, `ineffassign`,
`staticcheck`, `unused`) et le formateur `gofmt`. La config est la même dans tous les
repos Go d'ODIN. La version est figée dans le workflow (`GOLANGCI_LINT_VERSION`) ;
pour avoir la même en local :

```sh
go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0
make lint
```

Les erreurs de formatage se corrigent avec `make fmt`. Une erreur volontairement
ignorée s'écrit explicitement : `_ = f()`.

## Hook local pre-push (optionnel)

À activer une fois par clone :

```sh
make hooks
```

Ça lance `git config core.hooksPath .githooks`. Ensuite, chaque `git push` lance
golangci-lint (s'il est installé), `go vet` et les tests, et annule le push si l'un
d'eux échoue. Contournable avec `git push --no-verify` : c'est la CI GitHub qui fait foi.

## Protéger `main`

Le workflow ne fait que donner un statut ; c'est la protection de branche qui bloque
le merge. Un admin du repo la crée dans **Settings → Rules → Rulesets → New branch
ruleset** :

- Nom `protect-main`, enforcement **Active**, bypass list vide
- Target : **Include default branch**
- Règles :
  - Restrict deletions
  - Block force pushes
  - Require a pull request before merging
  - Require status checks to pass → ajouter `lint`, `test` et `commitlint`

Un check n'apparaît dans la liste qu'après avoir tourné au moins une fois sur le repo.

## Lancer les contrôles à la main

```sh
make lint
make vet
make test
# ou exactement ce que fait le hook :
sh .githooks/pre-push
```

Le détecteur de race (`-race`) a besoin de CGO et d'un compilateur C.
