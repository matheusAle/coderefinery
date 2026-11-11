pub fn clamp(n: f64, lo: f64, hi: f64) -> f64 {
    if n < lo {
        return lo;
    }
    if n > hi {
        return hi;
    }
    n
}

pub fn round2(n: f64) -> f64 {
    (n * 100.0).round() / 100.0
}

pub fn to_cents(n: f64) -> i64 {
    (n * 100.0).round() as i64
}

pub fn percent_of(part: f64, total: f64) -> f64 {
    if total == 0.0 {
        return 0.0;
    }
    part / total * 100.0
}
