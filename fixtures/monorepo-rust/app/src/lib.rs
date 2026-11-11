use core_lib::{clamp, round2, to_cents};

pub fn price(unit: f64, qty: f64, discount_pct: f64) -> f64 {
    let off = clamp(discount_pct, 0.0, 50.0);
    round2(unit * qty * (1.0 - off / 100.0))
}

pub fn price_in_cents(unit: f64, qty: f64, discount_pct: f64) -> i64 {
    to_cents(price(unit, qty, discount_pct))
}

pub fn checkout_total(lines: &[(f64, f64, f64)]) -> f64 {
    lines.iter().map(|&(unit, qty, pct)| price(unit, qty, pct)).sum()
}
