"""Serwer uvicorn z limitami dla klientów, którzy nie odbierają danych."""

import asyncio
import socket
from typing import Any

import uvicorn
from uvicorn.protocols.http.httptools_impl import HttpToolsProtocol
from uvicorn.protocols.utils import ClientDisconnected
from uvicorn.protocols.websockets.websockets_sansio_impl import WebSocketsSansIOProtocol

HTTP_PATIENCE = 60  # sekundy
SOCKET_PATIENCE = 10
MAX_MESSAGE = 4 << 10
# Bez tego limitu system trzyma do kilku MB na każde połączenie, a ta pamięć liczy się do limitu kontenera.
SEND_BUFFER = 64 << 10


class Stalled:
    """Odlicza, od kiedy dane czekają na odebranie, i zrywa połączenie, które stoi za długo.

    Samo zamknięcie nie wystarcza: serwer czeka wtedy, aż klient odbierze resztę, a on może nie odebrać jej nigdy.
    """

    def __init__(self, seconds: float) -> None:
        self._seconds = seconds
        self._timer: asyncio.TimerHandle | None = None

    def start(self, transport: asyncio.Transport) -> None:
        self.stop()
        self._timer = asyncio.get_running_loop().call_later(self._seconds, transport.abort)

    def stop(self) -> None:
        if self._timer:
            self._timer.cancel()
            self._timer = None


class Http(HttpToolsProtocol):
    def __init__(self, *args: Any, **kwargs: Any) -> None:
        super().__init__(*args, **kwargs)
        self._stalled = Stalled(HTTP_PATIENCE)

    def connection_made(self, transport: asyncio.Transport) -> None:  # type: ignore[override]
        # Połączenia WebSocket też zaczynają się tutaj.
        transport.get_extra_info("socket").setsockopt(socket.SOL_SOCKET, socket.SO_SNDBUF, SEND_BUFFER)
        super().connection_made(transport)

    def pause_writing(self) -> None:
        super().pause_writing()
        self._stalled.start(self.transport)

    def resume_writing(self) -> None:
        super().resume_writing()
        self._stalled.stop()

    def connection_lost(self, exc: Exception | None) -> None:
        self._stalled.stop()
        super().connection_lost(exc)


class WebSocket(WebSocketsSansIOProtocol):
    def __init__(self, *args: Any, **kwargs: Any) -> None:
        super().__init__(*args, **kwargs)
        self._stalled = Stalled(SOCKET_PATIENCE)

    def pause_writing(self) -> None:
        super().pause_writing()
        self._stalled.start(self.transport)

    def resume_writing(self) -> None:
        super().resume_writing()
        self._stalled.stop()

    def connection_lost(self, exc: Exception | None) -> None:
        self._stalled.stop()
        super().connection_lost(exc)

    async def send(self, message: Any) -> None:
        """Wraca dopiero, gdy klient odbiera dane, więc pokój wie, ile ich naprawdę czeka."""
        if self.handshake_complete and self.close_sent:
            raise ClientDisconnected  # klient rozłączył się, zanim aplikacja się o tym dowiedziała
        await super().send(message)
        await self.writable.wait()


def server(app: Any, host: str, port: int) -> uvicorn.Server:
    return uvicorn.Server(
        uvicorn.Config(
            app,
            host=host,
            port=port,
            http=Http,
            ws=WebSocket,
            ws_max_size=MAX_MESSAGE,
            ws_ping_interval=25,
            ws_ping_timeout=10,
            ws_per_message_deflate=False,  # osobna pamięć na każde połączenie, a wiadomości są małe
            access_log=False,
            log_config=None,
            proxy_headers=False,  # adres klienta czyta bramka
            server_header=False,
            timeout_keep_alive=120,
            timeout_graceful_shutdown=8,
        )
    )
