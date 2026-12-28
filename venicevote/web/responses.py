"""Odpowiedzi z błędami i nagłówki wspólne dla całego API."""

from starlette.responses import Response

from venicevote.core.errors import AppError
from venicevote.core.model import Model

HEADERS = {"Cache-Control": "no-store", "X-Content-Type-Options": "nosniff"}


class Error(Model):
    code: str
    message: str


def error_response(error: AppError) -> Response:
    text = Error(code=error.code, message=error.message).json_text()
    return Response(text, error.status, HEADERS, "application/json")


def bad_request() -> AppError:
    return AppError(400, "bad_request", "Nieprawidłowe żądanie.")
