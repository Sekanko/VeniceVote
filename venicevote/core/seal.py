import base64
import hashlib
import os

from cryptography.exceptions import InvalidTag
from cryptography.hazmat.primitives.ciphers.aead import AESGCM

_NONCE = 12


class BadSeal(Exception):
    pass


class Sealer:
    """Szyfruje AES-GCM. Etykieta wiąże szyfrogram z jego przeznaczeniem."""

    def __init__(self, key: bytes) -> None:
        self._aes = AESGCM(key)

    def seal(self, label: str, plain: bytes) -> bytes:
        nonce = os.urandom(_NONCE)
        return nonce + self._aes.encrypt(nonce, plain, label.encode())

    def open(self, label: str, sealed: bytes) -> bytes:
        try:
            return self._aes.decrypt(sealed[:_NONCE], sealed[_NONCE:], label.encode())
        except (InvalidTag, ValueError) as error:
            raise BadSeal from error


def hash_token(token: str) -> bytes:
    return hashlib.sha256(token.encode()).digest()


def b64(raw: bytes) -> str:
    return base64.urlsafe_b64encode(raw).rstrip(b"=").decode()


def unb64(text: str) -> bytes:
    """Zgłasza ValueError, gdy to nie jest base64."""
    return base64.b64decode(text + "=" * (-len(text) % 4), altchars=b"-_", validate=True)
