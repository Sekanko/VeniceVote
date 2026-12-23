# VeniceVote: backend

API i pokoje na żywo dla VeniceVote: ankiety, w których głosy graczy tworzą koło fortuny. Jeden
program w Go z bazą SQLite w tym samym procesie. Interfejs jest w osobnym repozytorium
`VeniceVote-frontend`, a logowanie zapewnia SekankoAuth.

## Uruchomienie lokalne

```bash
make auth
```

```bash
make run
```

Pierwsze polecenie to zastępczy serwer logowania z czterema gotowymi osobami (port 8090), drugie to
backend (port 8082). Potem uruchom frontend. Prawdziwe SekankoAuth też zadziała: jego profil lokalny
ma klienta `venicevote`, więc wystarczy `AUTH_ISSUER=http://localhost:8080 make run`.

| Polecenie       | Co robi                                                                    |
| --------------- | -------------------------------------------------------------------------- |
| `make test`     | testy z wykrywaniem wyścigów                                               |
| `make vet`      | formatowanie i analiza kodu                                                |
| `make generate` | kod z `api/openapi.yaml` i zapytań SQL; uruchom po każdej ich zmianie      |
| `make load`     | 200 połączeń w 20 pokojach; wypisuje opóźnienia i zużycie pamięci          |

## Budowa

| Katalog             | Zawartość                                                                  |
| ------------------- | -------------------------------------------------------------------------- |
| `api/openapi.yaml`  | kontrakt REST i wiadomości WebSocket, wspólny z frontendem i przyszłą aplikacją mobilną |
| `internal/auth`     | logowanie OIDC, sesje, powiadomienia o usunięciu konta                     |
| `internal/polls`    | ankiety, głosy, szablony                                                   |
| `internal/wheel`    | udziały w kole i losowanie                                                 |
| `internal/room`     | pokoje: obecność, gotowość, czat, wspólny start koła                       |
| `internal/store`    | baza, migracje, kopie zapasowe                                             |

Zasady, które łatwo zepsuć:

- Każda osoba ma równy udział: kto wybiera trzy opcje, daje każdej 1/3 swojego udziału. Opcje
  specjalne zabierają swój procent całego koła, reszta należy do graczy.
- Wynik losuje i zapisuje backend, zanim koło ruszy. Przeglądarki tylko go odtwarzają.
- Pokoje żyją w pamięci, dlatego działa jedna instancja programu naraz.

## Wdrożenie

Klienta w SekankoAuth zarejestruj jako poufnego:

| Pole                               | Wartość                                                         |
| ---------------------------------- | --------------------------------------------------------------- |
| redirect                           | `https://venicevote.sekankodev.pl/api/auth/callback`            |
| post-logout                        | `https://venicevote.sekankodev.pl/`                             |
| scope                              | `openid profile`                                                |
| powiadomienia o usunięciu konta    | `https://venicevote.sekankodev.pl/api/auth/account-deleted`     |

```bash
cp .env.example .env
```

```bash
mkdir -m 700 backups && sudo chown 65532:65532 backups
```

```bash
docker compose -f compose.prod.yaml up -d --build
```

## Kopie zapasowe

Program codziennie zapisuje spójną kopię w `backups/venicevote-RRRR-MM-DD.db` i kasuje starsze niż
14 dni. Kopie leżą na tym samym serwerze, więc przed awarią dysku chroni dopiero przeniesienie ich
gdzie indziej.

Odtworzenie kopii z wybranego dnia zastępuje bieżącą bazę:

```bash
docker compose -f compose.prod.yaml stop
```

```bash
docker run --rm -v venicevote_data:/data -v "$PWD/backups:/backups:ro" alpine sh -c 'rm -f /data/venicevote.db-wal /data/venicevote.db-shm && cp /backups/venicevote-RRRR-MM-DD.db /data/venicevote.db && chown 65532:65532 /data/venicevote.db'
```

```bash
docker compose -f compose.prod.yaml up -d
```

Konta usunięte po wykonaniu kopii program usuwa ponownie przy starcie, na podstawie listy
`backups/usuniete-konta.jsonl`. Nie kasuj jej i przenoś ją razem z kopiami.
