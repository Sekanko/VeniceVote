from pathlib import Path
from typing import Any

import pytest

from venicevote.core import config
from venicevote.core.config import ConfigError, from_env

ENV = {
    "PUBLIC_URL": "https://venicevote.example/",
    "AUTH_ISSUER": "https://auth.example",
    "AUTH_CLIENT_ID": "a",
    "AUTH_CLIENT_SECRET": "b",
    "SECRET_KEY": "0" * 64,
    "SMTP_HOST": "smtp.example",
}


def test_configuration() -> None:
    found = from_env(ENV)
    assert (found.public_url, found.host, found.port, found.secure) == ("https://venicevote.example", "", 8082, True)
    assert from_env(ENV | {"ADDR": "127.0.0.1:9000"}).port == 9000
    assert not found.discord.enabled and found.mail == config.Mail(host="smtp.example")


@pytest.mark.parametrize(
    "change",
    [
        {"SECRET_KEY": "krótki"},
        {"PUBLIC_URL": "https://venicevote.example/app"},
        {"AUTH_CLIENT_ID": ""},
        {"SMTP_HOST": ""},
        {"DISCORD_BOT_TOKEN": "x"},
        {"BACKUP_RETENTION_DAYS": "0"},
        {"CONTACT_EMAIL": "nie adres"},
        {"ADDR": ":abc"},
    ],
)
def test_wrong_configuration_is_reported(change: dict[str, Any]) -> None:
    with pytest.raises(ConfigError):
        from_env(ENV | change)


def test_example_configuration_is_complete() -> None:
    example = (Path(__file__).parents[2] / ".env.example").read_text("utf-8")
    names = {line.split("=")[0] for line in example.splitlines() if "=" in line and not line.startswith("#")}
    assert set(ENV) <= names
