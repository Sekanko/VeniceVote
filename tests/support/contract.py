"""Sprawdza odpowiedzi i wiadomości z kontraktem api/openapi.yaml."""

import re
from functools import cache
from pathlib import Path
from typing import Any

import yaml
from jsonschema import Draft4Validator

DOC = yaml.safe_load((Path(__file__).parents[2] / "api" / "openapi.yaml").read_text("utf-8"))


@cache
def _validator(name: str) -> Draft4Validator:
    """Schematy z OpenAPI 3.0 to podzbiór JSON Schema w wersji 4."""
    return Draft4Validator({"$ref": f"#/components/schemas/{name}", "components": DOC["components"]})


def check_message(message: Any) -> None:
    _validator("ServerMessage").validate(message)


def check_response(method: str, path: str, status: int, body: Any) -> None:
    schema = _schema(method, path.split("?")[0], status)
    if schema:
        Draft4Validator(schema | {"components": DOC["components"]}).validate(body)
    elif body is not None:
        raise AssertionError(f"{method} {path}: {status} nie ma treści w kontrakcie, a przyszło {body}")


def routes() -> set[tuple[str, str]]:
    return {(method.upper(), path) for path, item in DOC["paths"].items() for method in item if method in METHODS}


METHODS = ("get", "post", "put", "delete")


def _schema(method: str, path: str, status: int) -> dict[str, Any] | None:
    for template, item in sorted(DOC["paths"].items(), key=lambda pair: pair[0].count("{")):
        if method.lower() in item and re.fullmatch(re.sub(r"\{\w+}", "[^/]+", template), path):
            if status >= 400:
                return {"$ref": "#/components/schemas/Error"}
            response = item[method.lower()]["responses"][str(status)]
            found: dict[str, Any] | None = response.get("content", {}).get("application/json", {}).get("schema")
            return found
    raise AssertionError(f"{method} {path} nie ma w kontrakcie")
