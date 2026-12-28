"""Odbieranie i wysyłanie treści z limitem rozmiaru i czasu."""

import asyncio

from starlette.datastructures import MutableHeaders
from starlette.types import Message, Receive, Send

from venicevote.web.responses import HEADERS, bad_request

READ_TIMEOUT = 30  # sekundy na przysłanie całego żądania
CHUNK = 64 << 10


class TooSlow(Exception):
    pass


async def read(receive: Receive, limit: int) -> bytes:
    body = bytearray()
    try:
        async with asyncio.timeout(READ_TIMEOUT):
            while True:
                message = await receive()
                if message["type"] != "http.request":  # klient się rozłączył
                    raise bad_request()
                body += message.get("body", b"")
                if len(body) > limit:
                    raise bad_request()
                if not message.get("more_body"):
                    return bytes(body)
    except TimeoutError:
        raise bad_request() from None


def replay(body: bytes, receive: Receive) -> Receive:
    given = False

    async def again() -> Message:
        nonlocal given
        if given:
            return await receive()
        given = True
        return {"type": "http.request", "body": body, "more_body": False}

    return again


def deliver(send: Send, seconds: float) -> Send:
    """Dodaje wspólne nagłówki i wysyła treść w kawałkach.

    Serwer przyjmuje kolejny kawałek dopiero, gdy klient odebrał poprzednie, więc żądanie zajmuje miejsce w limitach
    aż do końca wysyłania, a wielka odpowiedź nie czeka w pamięci poza nimi.
    """

    async def pass_on(message: Message) -> None:
        if message["type"] == "http.response.start":
            MutableHeaders(scope=message).update(HEADERS)
            await send(message)
            return
        body, kind = message.get("body", b""), message["type"]
        try:
            async with asyncio.timeout(seconds):
                for start in range(0, len(body), CHUNK):
                    await send({"type": kind, "body": body[start : start + CHUNK], "more_body": True})
                await send({"type": kind, "body": b"", "more_body": message.get("more_body", False)})
        except TimeoutError:
            raise TooSlow from None

    return pass_on
