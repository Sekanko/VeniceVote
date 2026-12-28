"""Rozmowa z serwerem SMTP."""

import ipaddress
import logging
import smtplib
import ssl
from email.headerregistry import Address
from email.message import EmailMessage
from email.policy import SMTP
from email.utils import formatdate, make_msgid, parseaddr

from venicevote.core.config import Mail

log = logging.getLogger(__name__)

TIMEOUT = 20


class Smtp:
    """Bez ustawionego serwera (tylko lokalnie) e-maile trafiają do logu."""

    def __init__(self, config: Mail) -> None:
        self._config = config

    def send(self, to: str, subject: str, body: str) -> None:
        config = self._config
        if not config.host:
            log.info("e-mail (brak SMTP_HOST, tylko w logu) do %s: %s\n%s", to, subject, body)
            return
        message = self._message(to, subject, body)
        with smtplib.SMTP(config.host, config.port, timeout=TIMEOUT) as smtp:
            smtp.ehlo()
            if smtp.has_extn("starttls"):
                smtp.starttls(context=ssl.create_default_context())
            elif not _local(config.host):
                raise smtplib.SMTPNotSupportedError("serwer SMTP nie obsługuje STARTTLS")
            if config.username:
                smtp.login(config.username, config.password)
            smtp.sendmail(parseaddr(config.sender)[1], to, message.as_bytes())

    def _message(self, to: str, subject: str, body: str) -> EmailMessage:
        name, sender = parseaddr(self._config.sender)
        message = EmailMessage(policy=SMTP)
        message["From"] = Address(name, addr_spec=sender)
        message["To"] = to
        message["Reply-To"] = self._config.contact
        message["Subject"] = subject
        message["Date"] = formatdate(localtime=True)
        message["Message-ID"] = make_msgid(domain=sender.partition("@")[2])
        message["Auto-Submitted"] = "auto-generated"
        message.set_content(body, cte="quoted-printable")
        return message


def _local(host: str) -> bool:
    try:
        return ipaddress.ip_address(host).is_loopback
    except ValueError:
        return host == "localhost"
