from collections.abc import Iterator
from pathlib import Path

import pytest

from tests.support.harness import App


@pytest.fixture
def app(tmp_path: Path) -> Iterator[App]:
    app = App(tmp_path)
    yield app
    app.close()
