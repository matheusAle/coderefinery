//! Logged errors fixture: every test passes, yet the code logs.

/// Moves `amount` out of `balance`; an overdraft is refused with a message.
pub fn withdraw(balance: u64, amount: u64) -> u64 {
    if amount > balance {
        eprintln!("error: withdrawal of {} refused, balance is {}", amount, balance);
        return balance;
    }
    balance - amount
}

/// Parses an amount, falling back to 0 when parsing panics.
pub fn parse_or_zero(text: &str) -> u64 {
    std::panic::catch_unwind(|| strict_parse(text)).unwrap_or(0)
}

fn strict_parse(text: &str) -> u64 {
    text.parse().expect("not an amount")
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn withdraw_within_balance() {
        assert_eq!(withdraw(10, 3), 7);
    }

    #[test]
    fn withdraw_past_balance_keeps_it() {
        assert_eq!(withdraw(1, 3), 1);
    }

    #[test]
    fn bad_amount_is_zero() {
        assert_eq!(parse_or_zero("12x"), 0);
    }
}
