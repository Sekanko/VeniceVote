"""Powiadomienie z SekankoAuth o usuniętym koncie (Security Event Token, RFC 8417)."""

import jwt

from venicevote.accounts.oidc import SekankoAuth, Unusable
from venicevote.core.clock import now_ms

ACCOUNT_DELETED = "https://schemas.sekankodev.pl/secevent/account-deleted"
MAX_EVENT_AGE = 600  # SekankoAuth podpisuje każdą próbę od nowa, więc starszy token to powtórka cudzej wiadomości
MAX_CLOCK_SKEW = 60


async def verify(auth: SekankoAuth, token: str) -> tuple[str, str]:
    """Zwraca id konta i id zdarzenia.

    Musi odróżnić zdarzenie od ID tokena i access tokena: podpisuje je ten sam klucz.
    """
    try:
        kind = jwt.get_unverified_header(token).get("typ")
    except jwt.PyJWTError as error:
        raise Unusable("to nie jest token") from error
    if kind != "secevent+jwt":
        raise Unusable("to nie jest token zdarzenia")
    # Zdarzenie nie ma `exp`; świeżość sprawdzamy po `iat`.
    claims = await auth.verify(token, audience=auth.client_id, expires=False)
    issued, events = claims.get("iat"), claims.get("events")
    if not isinstance(issued, int | float) or not -MAX_CLOCK_SKEW <= now_ms() / 1000 - issued <= MAX_EVENT_AGE:
        raise Unusable("zdarzenie nie jest świeże")
    if claims.get("nonce") is not None:
        raise Unusable("zdarzenie ma nonce")
    if not isinstance(events, dict) or ACCOUNT_DELETED not in events:
        raise Unusable("zdarzenie nie dotyczy usunięcia konta")
    if not claims["sub"] or not isinstance(claims.get("jti"), str) or not claims["jti"]:
        raise Unusable("brak sub albo jti")
    return claims["sub"], claims["jti"]
