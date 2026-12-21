fn shout(name: &str) -> String {
    if name.len() > 12 {
        return String::from("NAME TOO LONG");
    }
    format!("HELLO, {}! ({})", name.to_uppercase(), greet::initial(name))
}

fn main() {
    let name = std::env::args().nth(1).unwrap_or_default();
    println!("{}", shout(&name));
}
