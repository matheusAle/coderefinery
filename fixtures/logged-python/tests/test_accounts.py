from ledger.accounts import legacy_rate, parse_amount, withdraw


def test_withdraw_within_balance():
    assert withdraw(100, 30) == 70


def test_withdraw_past_balance_keeps_it():
    assert withdraw(10, 30) == 10


def test_legacy_rate():
    assert legacy_rate(50) == 0.5


class TestParse:
    def test_bad_amount_is_zero(self):
        assert parse_amount("12x") == 0
