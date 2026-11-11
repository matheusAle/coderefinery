import pytest

from mapi.checkout import checkout_total

pytestmark = pytest.mark.integration


def test_checkout_adds_the_lines():
    assert checkout_total([(10, 1, 0), (4, 2, 50)]) == 14
