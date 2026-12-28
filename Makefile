BIN := .venv/bin

.PHONY: auth run test lint format load

auth: .venv/ready ## zastępczy serwer logowania i Discord na :8090
	$(BIN)/python -m dev

run: .venv/ready ## backend na :8082 z ustawieniami dla make auth; własne wartości wpisz w .env.local
	set -a; . ./.env.dev; [ ! -f .env.local ] || . ./.env.local; set +a; exec $(BIN)/python -m venicevote

test: .venv/ready
	$(BIN)/python -m pytest

lint: .venv/ready
	$(BIN)/ruff check .
	$(BIN)/ruff format --check .
	$(BIN)/mypy

format: .venv/ready ## poprawia formatowanie i kolejność importów
	$(BIN)/ruff check --fix .
	$(BIN)/ruff format .

load: .venv/ready ## 200 połączeń w 20 pokojach; wymaga uruchomionych: make auth, make run i frontendu
	$(BIN)/python -m dev.load

# Biblioteki są w folderze .venv i odświeżają się po zmianie requirements*.txt. Plik ready powstaje dopiero po udanej
# instalacji, więc przerwaną zaczyna się od nowa.
.venv/ready: requirements.txt requirements-dev.txt
	python3 -m venv .venv
	$(BIN)/pip install --quiet --disable-pip-version-check -r requirements-dev.txt
	touch $@
