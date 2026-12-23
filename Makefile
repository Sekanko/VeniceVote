OAPI := github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.9.0
SQLC := github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1

.PHONY: generate test vet run auth load

generate: ## typy z OpenAPI i zapytania z SQL
	CGO_ENABLED=0 go run $(OAPI) -config api/oapi-codegen.yaml api/openapi.yaml
	CGO_ENABLED=0 go run $(SQLC) generate -f internal/store/sqlc.yaml

test:
	go test -race ./...

vet:
	gofmt -l . | (! grep .)
	go vet ./...

auth: ## zastępczy serwer logowania na :8090 (bez SekankoAuth i Javy)
	go run ./cmd/devauth

run: ## backend na :8082 z ustawieniami dla devauth
	set -a; . ./.env.dev; set +a; go run ./cmd/server

load: ## 200 połączeń w 20 pokojach; wymaga uruchomionych: make auth, make run i frontendu
	go run ./cmd/loadtest
