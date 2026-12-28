"""Ustawienia ze zmiennych środowiskowych."""

import re
from collections.abc import Mapping
from dataclasses import dataclass, field
from email.utils import parseaddr
from urllib.parse import urlsplit

EMAIL = re.compile(r"[\w!#$%&'*+/=?^`{|}~-]+(\.[\w!#$%&'*+/=?^`{|}~-]+)*@[a-z0-9-]+(\.[a-z0-9-]+)+", re.A | re.I)


class ConfigError(Exception):
    pass


@dataclass(frozen=True)
class Discord:
    """Bot, który wysyła wyniki. Bez tych danych aplikacja działa, tylko nie oferuje wysyłania."""

    url: str = "https://discord.com"  # lokalnie zastępczy serwer z `make auth`
    client_id: str = ""
    client_secret: str = ""
    bot_token: str = ""

    @property
    def enabled(self) -> bool:
        return self.bot_token != ""


@dataclass(frozen=True)
class Mail:
    """Serwer SMTP. Bez niego (tylko lokalnie) e-maile trafiają do logu."""

    host: str = ""
    port: int = 587
    username: str = ""
    password: str = ""
    sender: str = "VeniceVote <no-reply@sekankodev.pl>"
    contact: str = "kontakt@sekankodev.pl"  # punkt kontaktowy z regulaminu; tu przychodzą zgłoszenia i odpowiedzi


@dataclass(frozen=True)
class Config:
    public_url: str  # adres widoczny w przeglądarce, bez ukośnika na końcu
    issuer: str  # adres SekankoAuth
    client_id: str
    client_secret: str
    secret_key: bytes  # 32 bajty: szyfruje tokeny w bazie i ciasteczko logowania
    host: str = ""  # pusty = wszystkie interfejsy
    port: int = 8082
    db_path: str = "data/venicevote.db"
    backup_dir: str = ""  # pusty = bez kopii zapasowych
    backup_days: int = 14
    discord: Discord = field(default_factory=Discord)
    mail: Mail = field(default_factory=Mail)

    @property
    def secure(self) -> bool:
        """Czy ciasteczka mają działać tylko po HTTPS. Lokalnie używamy http."""
        return self.public_url.startswith("https://")


def from_env(env: Mapping[str, str]) -> Config:
    """Zgłasza wszystkie błędy naraz, żeby nie poprawiać ich po jednym."""
    problems: list[str] = []

    def required(name: str) -> str:
        if not env.get(name):
            problems.append(f"ustaw zmienną {name}")
        return env.get(name, "")

    def number(name: str, fallback: int, text: str | None = None) -> int:
        text = text if text is not None else env.get(name) or str(fallback)
        if not text.isascii() or not text.isdigit() or int(text) < 1:
            problems.append(f"{name} musi być liczbą dodatnią")
            return fallback
        return int(text)

    host, _, port = (env.get("ADDR") or ":8082").rpartition(":")
    key = required("SECRET_KEY")
    if not re.fullmatch(r"[0-9a-fA-F]{64}", key):
        problems.append("SECRET_KEY musi mieć 64 znaki szesnastkowe (openssl rand -hex 32)")
        key = ""
    config = Config(
        host=host.strip("[]"),
        port=number("ADDR", 8082, port),
        public_url=required("PUBLIC_URL").rstrip("/"),
        db_path=env.get("DB_PATH") or Config.db_path,
        issuer=required("AUTH_ISSUER"),
        client_id=required("AUTH_CLIENT_ID"),
        client_secret=required("AUTH_CLIENT_SECRET"),
        secret_key=bytes.fromhex(key),
        backup_dir=env.get("BACKUP_DIR", ""),
        backup_days=number("BACKUP_RETENTION_DAYS", 14),
        discord=Discord(
            url=(env.get("DISCORD_URL") or Discord.url).rstrip("/"),
            client_id=env.get("DISCORD_CLIENT_ID", ""),
            client_secret=env.get("DISCORD_CLIENT_SECRET", ""),
            bot_token=env.get("DISCORD_BOT_TOKEN", ""),
        ),
        mail=Mail(
            host=env.get("SMTP_HOST", ""),
            port=number("SMTP_PORT", 587),
            username=env.get("SMTP_USERNAME", ""),
            password=env.get("SMTP_PASSWORD", ""),
            sender=env.get("MAIL_FROM") or Mail.sender,
            contact=env.get("CONTACT_EMAIL") or Mail.contact,
        ),
    )
    if config.secure:
        required("SMTP_HOST")  # regulamin obiecuje potwierdzenia i decyzje e-mailem
    for address in (config.mail.sender, config.mail.contact):
        if not EMAIL.fullmatch(parseaddr(address)[1]):
            problems.append(f"nieprawidłowy adres e-mail {address!r}")
    d = config.discord
    if len({bool(d.client_id), bool(d.client_secret), bool(d.bot_token)}) > 1:
        problems.append("ustaw wszystkie trzy albo żadną: DISCORD_CLIENT_ID, DISCORD_CLIENT_SECRET, DISCORD_BOT_TOKEN")
    url = urlsplit(config.public_url)
    if url.scheme not in ("http", "https") or not url.netloc or url.path or url.query:
        problems.append("PUBLIC_URL musi mieć postać https://host, bez ścieżki")
    if problems:
        raise ConfigError("\n".join(problems))
    return config
