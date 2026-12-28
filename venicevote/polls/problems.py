"""Powody, dla których czegoś nie wolno zrobić z ankietą: kod i komunikat."""

NOT_OWNER = ("not_owner", "Może to zrobić tylko właściciel ankiety.")
NOT_PARTICIPANT = ("not_participant", "Nie jesteś przypisany do tej ankiety.")
JOIN_FIRST = ("join_first", "To głosowanie jest publiczne. Dołącz, żeby oddać głos.")
ENTRIES_CLOSED = ("entries_closed", "Do tego głosowania nie można już dołączyć.")
ALREADY_VOTED = ("already_voted", "Twój głos już został oddany.")
ALREADY_STARTED = ("already_started", "Ktoś już zagłosował, więc ankiety nie można zmienić.")
ALREADY_FINISHED = ("already_finished", "Ta ankieta jest już zakończona.")
VOTING_CLOSED = ("voting_closed", "Głosowanie jest już zamknięte.")
POLL_FULL = ("poll_full", "W tym głosowaniu nie ma już wolnych miejsc.")
NO_VOTES = ("no_votes", "Nikt jeszcze nie zagłosował. Możesz anulować ankietę.")
MANY_OBSERVERS = ("too_many_observers", "To głosowanie ma już komplet obserwatorów.")
VOTES_SEEN = (
    "votes_seen",
    "Ktoś już zagłosował. Kto obserwuje, widzi głosy innych, więc nie może już oddać swojego.",
)
