# VeniceVote: backend

API i pokoje na żywo dla VeniceVote: ankiety, w których głosy graczy tworzą koło fortuny. Aplikacja w Pythonie
(FastAPI) z bazą SQLite w tym samym procesie. Interfejs jest w osobnym repozytorium `VeniceVote-frontend`,
a logowanie zapewnia SekankoAuth.

## Uruchomienie lokalne

Potrzebny jest Python 3.13. Biblioteki instalują się same przy pierwszym poleceniu, w folderze `.venv`.

```bash
make auth
```

```bash
make run
```

Pierwsze polecenie to zastępczy serwer logowania z pięcioma gotowymi osobami (port 8090), drugie to
backend (port 8082). Potem uruchom frontend. Prawdziwe SekankoAuth też zadziała: jego profil lokalny
ma klienta `venicevote`, więc wystarczy `AUTH_ISSUER=http://localhost:8080 make run`.

`make auth` udaje też Discorda. Wiadomości wysłane przez bota zobaczysz pod
`http://localhost:8090/discord/`.

| Polecenie     | Co robi                                                                        |
| ------------- | ------------------------------------------------------------------------------ |
| `make test`   | testy: cały backend na prawdziwym porcie, z zastępczym logowaniem i Discordem  |
| `make lint`   | styl, formatowanie i typy                                                      |
| `make format` | poprawia formatowanie                                                          |
| `make load`   | 200 połączeń w 20 pokojach; wypisuje, jak szybko dociera start koła            |

## Budowa

`api/openapi.yaml` to kontrakt REST i wiadomości WebSocket, wspólny z frontendem i przyszłą aplikacją mobilną.
Testy sprawdzają z nim każdą odpowiedź, więc po zmianie API popraw też ten plik.

Program jest w folderze `venicevote`, podzielony na pakiety według tematów:

| Pakiet        | Czym się zajmuje                                                                    |
| ------------- | ----------------------------------------------------------------------------------- |
| `core`        | narzędzia bez wiedzy o ankietach: ustawienia, błędy, limity, szyfrowanie            |
| `database`    | baza SQLite i jej zmiany (`migrations`)                                             |
| `mail`        | kolejka e-maili i serwer SMTP                                                       |
| `web`         | serwer HTTP i bramka: pochodzenie żądania, sesja, limity                            |
| `accounts`    | logowanie przez SekankoAuth, sesje, osoby                                           |
| `polls`       | ankiety: tworzenie, głosowanie, listy, losowanie wyniku                             |
| `templates`   | szablony ankiet                                                                     |
| `live`        | sygnały o zmianach na listach ankiet, np. o nowym zaproszeniu                       |
| `rooms`       | pokoje: obecność, gotowość, czat, wspólny start koła                                |
| `discord`     | podłączone serwery Discorda i wysyłanie wyników                                     |
| `moderation`  | zgłoszenia treści i decyzje administratora                                          |
| `erasure`     | usuwanie danych kont skasowanych w SekankoAuth                                      |
| `maintenance` | kopie zapasowe i sprzątanie bazy                                                    |

W pakietach powtarzają się te same nazwy plików: `routes.py` to adresy API, `models.py` to dane wymieniane
z klientami, a `service.py` to główna logika. Testy w folderze `tests` mają taki sam układ.

Ankiety są największe, więc ich logika jest w kilku plikach:

| Plik w `polls`  | Zawartość                                                                  |
| --------------- | -------------------------------------------------------------------------- |
| `access.py`     | kto co widzi i co może                                                     |
| `management.py` | co robi właściciel: tworzy, zmienia, zaprasza, zamyka, anuluje             |
| `voting.py`     | co robią pozostali: głosują, dołączają, obserwują, odrzucają zaproszenie   |
| `draws.py`      | kiedy koło rusza i jaki jest wynik; samo liczenie jest w `wheel.py`        |
| `validation.py` | sprawdzanie danych ankiety i szablonu                                      |
| `repository.py` | zapytania do bazy; listy ankiet są w `listing.py`                          |
| `events.py`     | o czym ankiety mówią reszcie aplikacji                                     |

Na samej górze zostały trzy pliki: `container.py` tworzy wszystkie usługi i łączy je ze sobą, `app.py` składa
z nich aplikację FastAPI, a `__main__.py` ją uruchamia.

Pakiet korzysta tylko z tych, które w pierwszej tabeli stoją nad nim. Pilnuje tego `tests/test_packages.py`.
Gdy informacja ma pójść w drugą stronę, np. ankieta zmieniła się i pokój ma to pokazać, pakiet nadaje sygnał
z `events.py`, a `container.py` ustala, kto go słucha.

Nowa część aplikacji to:

1. folder z plikami `models.py`, `service.py` i `routes.py`,
2. usługa utworzona w `container.py`,
3. trasy dopisane do `PARTS` w `app.py`,
4. miejsce na liście `ORDER` w `tests/test_packages.py`,
5. opis nowych tras w `api/openapi.yaml`.

Folder `dev` to narzędzia lokalne: zastępcze SekankoAuth i Discord oraz test obciążenia.

Zasady, które łatwo zepsuć:

- Każda osoba ma równy udział: kto wybiera trzy opcje, daje każdej 1/3 swojego udziału. Opcje
  specjalne zabierają swój procent całego koła, reszta należy do graczy.
- Wynik losuje i zapisuje backend, zanim koło ruszy. Przeglądarki tylko go odtwarzają.
- Obserwator widzi pokój i głosy, ale nie głosuje i nie liczy się do frekwencji. Skoro widzi cudze głosy, może
  zacząć głosować tylko do pierwszego oddanego głosu. Dotyczy to też właściciela, który nie głosuje.
- Pokoje żyją w pamięci, dlatego działa jedna instancja programu naraz, z jednym procesem.
- Wewnątrz `store.tx()` nie wolno używać `await`: baza ma jedno połączenie, a transakcja musi skończyć się,
  zanim ruszy cokolwiek innego.
- Każda nowa trasa wymaga zalogowania. Wyjątki wypisuje `PUBLIC` w `web/gate.py`.
- Zmiana bazy to nowy plik w `database/migrations` z następnym numerem. Program wykona go sam przy starcie.
- Link `/invite/…` dopisuje do głosujących każdego, kto go otworzy, dopóki zapisy są otwarte. W prywatnej
  ankiecie dostaje go z API tylko właściciel.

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
