"""Uruchamia serwer: `python -m venicevote`."""

import logging
import os
import sys

from venicevote.app import create_app
from venicevote.core.config import ConfigError, from_env
from venicevote.web.server import server


def main() -> int:
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(name)s: %(message)s")
    for noisy in ("httpx", "httpcore", "uvicorn.error"):
        logging.getLogger(noisy).setLevel(logging.WARNING)
    try:
        config = from_env(os.environ)
    except ConfigError as error:
        logging.error("nieprawidłowe ustawienia:\n%s", error)
        return 1
    app = create_app(config)
    logging.info("VeniceVote działa na porcie %d, adres %s", config.port, config.public_url)
    server(app, config.host, config.port).run()
    return 0


if __name__ == "__main__":
    sys.exit(main())
