.PHONY: run build install test vet fmt docker-build docker-dev lint hooks

run:
	go run .

build:
	go build -o bin/ .

# Installe odin dans ~/.local/bin (à relancer après un git pull).
install:
	mkdir -p $(HOME)/.local/bin
	go build -o $(HOME)/.local/bin/odin .

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -w cmd internal ui main.go

docker-build:
	docker build -t cli .

# Lance le CLI dans un conteneur avec hot-reload (bind mount du code).
# Pas de port : cli n'expose aucun serveur réseau.
docker-dev:
	docker run --rm -it \
		-v "$(PWD)":/app \
		-v /app/tmp \
		cli

# Lint (golangci-lint v2, config dans .golangci.yml). Voir docs/PIPELINE.md.
lint:
	golangci-lint run ./...

# Active les hooks git du repo (lint + tests avant chaque push).
hooks:
	git config core.hooksPath .githooks
