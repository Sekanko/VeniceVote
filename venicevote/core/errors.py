"""Błędy, które wolno pokazać klientowi API: stały kod dla programu i polski komunikat dla człowieka."""

import logging

log = logging.getLogger(__name__)


class AppError(Exception):
    def __init__(self, status: int, code: str, message: str) -> None:
        super().__init__(f"{code}: {message}")
        self.status, self.code, self.message = status, code, message


class Unauthenticated(AppError):
    def __init__(self) -> None:
        super().__init__(401, "unauthenticated", "Zaloguj się, aby kontynuować.")


class Forbidden(AppError):
    def __init__(self, code: str, message: str) -> None:
        super().__init__(403, code, message)


class NotFound(AppError):
    def __init__(self) -> None:
        super().__init__(404, "not_found", "Nie znaleziono.")


class Conflict(AppError):
    def __init__(self, code: str, message: str) -> None:
        super().__init__(409, code, message)


class Invalid(AppError):
    def __init__(self, message: str) -> None:
        super().__init__(422, "invalid", message)


class TooMany(AppError):
    def __init__(self, message: str = "Za dużo zapytań. Spróbuj za chwilę.", code: str = "too_many_requests") -> None:
        super().__init__(429, code, message)


class Internal(AppError):
    def __init__(self) -> None:
        super().__init__(500, "internal", "Coś poszło nie tak. Spróbuj ponownie.")


def public(error: Exception) -> AppError:
    """Zamienia dowolny błąd na bezpieczny dla klienta. Nieznane trafiają tylko do logu."""
    if isinstance(error, AppError):
        return error
    log.error("błąd wewnętrzny", exc_info=error)
    return Internal()
