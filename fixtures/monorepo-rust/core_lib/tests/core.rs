use core_lib::{clamp, round2};

#[test]
fn clamp_lifts_a_value_below_the_range() {
    assert_eq!(clamp(-5.0, 0.0, 10.0), 0.0);
}

#[test]
fn clamp_keeps_a_value_inside_the_range() {
    assert_eq!(clamp(4.0, 0.0, 10.0), 4.0);
}

#[test]
fn round2_keeps_two_decimals() {
    assert_eq!(round2(2.345678), 2.35);
}
