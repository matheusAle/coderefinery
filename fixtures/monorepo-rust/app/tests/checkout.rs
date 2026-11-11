use app::checkout_total;

#[test]
fn checkout_adds_the_lines() {
    assert_eq!(checkout_total(&[(10.0, 1.0, 0.0), (4.0, 2.0, 50.0)]), 14.0);
}
