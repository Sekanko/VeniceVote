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

`make auth` udaje też Discorda. Wiadomości wysłane przez bota zobaczysz pod
`http://localhost:8090/discord/`.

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
| `internal/discord`  | klient API Discorda i treść wiadomości                                     |
| `internal/announce` | podłączone serwery Discorda i wysyłanie wyników                            |
| `internal/moderation` | zgłoszenia treści, decyzje administratora i uzasadnienia                 |
| `internal/mail`     | kolejka e-maili i wysyłka przez SMTP                                       |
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

## Zgłoszenia treści

Regulamin obiecuje usuwanie nielegalnych treści po zgłoszeniu, więc ta część musi działać:

- **Administrator** to konto z rolą `ROLE_ADMIN` w SekankoAuth. Po nadaniu roli zaloguj się ponownie;
  w menu profilu pojawi się **Zgłoszenia treści**. Lokalnie jest nim Marco Foscari.
- **Poczta:** `SMTP_*` w `.env`, te same wartości co w SekankoAuth. Bez `SMTP_HOST` program na serwerze
  nie wystartuje, a lokalnie e-maile trafiają do logu.
- **`CONTACT_EMAIL`** to punkt kontaktowy. Przychodzą tam powiadomienia o zgłoszeniach i odwołania,
  więc czytaj tę skrzynkę. Adres zmień też we frontendzie, w `src/app/core/contact.ts`.

Formularz jest otwarty dla wszystkich, więc ma limity: 5 zgłoszeń naraz z jednego łącza, 5 potwierdzeń dziennie
na jedną skrzynkę i 20 na godzinę łącznie. Przy zalewie zgłoszeń powiadomienia na `CONTACT_EMAIL` przychodzą
najwyżej 10 razy na godzinę, więc zajrzyj wtedy na listę.

Rozpatrzone zgłoszenia program kasuje po 12 miesiącach. Gdy zmienisz ten okres, listę zapisywanych
danych albo zasady, popraw też stronę „Prywatność” lub „Regulamin” i podnieś `sekanko.terms.version`
w SekankoAuth, żeby użytkownicy zaakceptowali nową wersję.

## Bot Discorda

Bez bota aplikacja działa normalnie, tylko nie oferuje wysyłania wyników.

1. Na https://discord.com/developers/applications utwórz aplikację. Jej nazwa i ikona to nazwa i
   ikona bota.
2. W zakładce **OAuth2** skopiuj Client ID i Client Secret, a w **Redirects** dodaj
   `https://venicevote.sekankodev.pl/api/discord/callback` (lokalnie
   `http://localhost:4200/api/discord/callback`).
3. W zakładce **Bot** utwórz token. **Public Bot** zostaw włączone, inaczej tylko Ty dodasz go do
   serwera. Uprawnień „Privileged Gateway Intents” bot nie potrzebuje.
4. Wpisz wartości do `.env`: `DISCORD_CLIENT_ID`, `DISCORD_CLIENT_SECRET`, `DISCORD_BOT_TOKEN`.
   Lokalnie wpisz je do `.env.local`, razem z `DISCORD_URL=https://discord.com`.

Token bota i Client Secret to sekrety: kto je zna, może pisać na wszystkich podłączonych serwerach.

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
