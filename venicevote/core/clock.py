import time


def now_ms() -> int:
    """Czas w milisekundach od epoki, tak jak w bazie i w API."""
    return time.time_ns() // 1_000_000
