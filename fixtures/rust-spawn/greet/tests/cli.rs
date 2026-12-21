use std::process::Command;

#[test]
fn greets_by_name() {
    let out = Command::new(env!("CARGO_BIN_EXE_greet")).arg("ada").output().unwrap();
    assert_eq!(String::from_utf8(out.stdout).unwrap(), "HELLO, ADA! (a)\n");
}

#[test]
fn initial_of_an_empty_name() {
    assert_eq!(greet::initial(""), '?');
}
