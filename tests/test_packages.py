"""Pilnuje, żeby pakiety zależały od siebie tylko w jedną stronę."""

import ast
from collections.abc import Iterator
from pathlib import Path

import venicevote

ROOT = Path(venicevote.__file__).parent

# Pakiet może korzystać tylko z tych, które stoją przed nim. Pliki na samej górze (container.py, app.py) łączą
# wszystko, więc żaden pakiet nie sięga do nich.
ORDER = [
    "core",
    "database",
    "mail",
    "web",
    "accounts",
    "polls",
    "templates",
    "live",
    "rooms",
    "discord",
    "moderation",
    "erasure",
    "maintenance",
]


def imported(file: Path) -> Iterator[str]:
    """Części naszego programu, z których korzysta plik."""
    for node in ast.walk(ast.parse(file.read_text("utf-8"))):
        names = [alias.name for alias in node.names] if isinstance(node, ast.Import | ast.ImportFrom) else []
        if isinstance(node, ast.ImportFrom):
            assert not node.level, f"{file}: import względny ukrywa, z czego korzysta plik"
            names = [f"{node.module}.{name}" for name in names]
        for name in names:
            root, _, rest = name.partition(".")
            if root == "venicevote":
                yield rest.partition(".")[0]


def test_every_package_has_its_place() -> None:
    assert {folder.parent.name for folder in ROOT.glob("*/__init__.py")} == set(ORDER)


def test_packages_use_only_earlier_ones() -> None:
    wrong = [
        f"{file.relative_to(ROOT)} korzysta z {used}"
        for i, package in enumerate(ORDER)
        for file in (ROOT / package).rglob("*.py")
        for used in imported(file)
        if used not in ORDER[: i + 1]
    ]
    assert wrong == []
