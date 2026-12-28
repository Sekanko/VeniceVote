"""Skąd przyszło żądanie: z naszej strony czy z obcej i z jakiego łącza."""

import ipaddress
from urllib.parse import urlsplit

from starlette.requests import HTTPConnection


def netloc(origin: str) -> str:
    try:
        return urlsplit(origin).netloc.lower()
    except ValueError:
        return ""


def same_origin(conn: HTTPConnection, method: str) -> bool:
    """Odrzuca zmiany z innych stron, także z sąsiednich subdomen, przed którymi SameSite nie chroni."""
    if method in ("GET", "HEAD", "OPTIONS"):
        return True
    site = conn.headers.get("Sec-Fetch-Site")
    if site:
        return site in ("same-origin", "none")
    origin = conn.headers.get("Origin")
    return not origin or netloc(origin) == conn.headers.get("Host", "").lower()


def client_ip(conn: HTTPConnection) -> str:
    """Ostatni wpis dopisuje nasze Caddy, wcześniejsze mógł podać sam klient."""
    forwarded = ",".join(conn.headers.getlist("X-Forwarded-For")).split(",")[-1].strip()
    return forwarded or (conn.client.host if conn.client else "")


def network(ip: str) -> tuple[str, str]:
    """Łącze, z którego przyszło żądanie, i pula, do której należy.

    W IPv6 łącze to cała sieć /64, bo tyle adresów dostaje jeden dom albo serwer; pula to sieć /48, największa, jaką
    zwykle dostaje jeden klient. W IPv4 puli nie ma.
    """
    try:
        address = ipaddress.ip_address(ip)
    except ValueError:
        return ip, ""
    if isinstance(address, ipaddress.IPv6Address):
        if address.ipv4_mapped is None:
            packed = int(address)
            return f"{ipaddress.IPv6Address(packed >> 64 << 64)}/64", f"{ipaddress.IPv6Address(packed >> 80 << 80)}/48"
        address = address.ipv4_mapped
    return str(address), ""
