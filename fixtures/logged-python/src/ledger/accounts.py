"""Logged errors fixture: every test passes, yet the code logs."""

import logging
import warnings

log = logging.getLogger("ledger")


def withdraw(balance, amount):
    if amount > balance:
        log.error("withdrawal of %d refused: balance is %d", amount, balance)
        return balance
    return balance - amount


def legacy_rate(rate):
    warnings.warn("legacy_rate() is deprecated, use rate()", DeprecationWarning, stacklevel=2)
    return rate / 100


def parse_amount(text):
    try:
        return int(text)
    except ValueError:
        log.exception("bad amount %r", text)
        return 0
