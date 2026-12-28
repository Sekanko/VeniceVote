"""Wspólna podstawa danych wymienianych z klientami. Kontrakt opisuje api/openapi.yaml."""

from pydantic import BaseModel, ConfigDict
from pydantic.alias_generators import to_camel


class Model(BaseModel):
    """W Pythonie snake_case, w JSON camelCase. Pól o wartości None nie wysyłamy."""

    model_config = ConfigDict(
        alias_generator=to_camel,
        validate_by_name=True,
        validate_by_alias=True,
        serialize_by_alias=True,
        strict=True,
        allow_inf_nan=False,
    )

    def json_text(self) -> str:
        return self.model_dump_json(exclude_none=True)
