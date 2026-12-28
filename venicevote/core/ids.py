import secrets
import time

_last = 0


def new_id() -> str:
    """UUIDv7. Każdy następny jest większy, więc sortowanie po id to sortowanie po czasie."""
    global _last
    # Milisekundy i 12 bitów ich ułamka.
    _last = max(time.time_ns() * 4096 // 1_000_000, _last + 1)
    value = (_last >> 12) << 80 | 7 << 76 | (_last & 0xFFF) << 64 | 2 << 62 | secrets.randbits(62)
    text = f"{value:032x}"
    return "-".join((text[:8], text[8:12], text[12:16], text[16:20], text[20:]))
