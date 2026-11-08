use calc::Calc;

#[test]
fn adds() {
    assert_eq!(Calc::new(100).add(1, 2), 3);
}
