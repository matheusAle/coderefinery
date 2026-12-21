pub fn initial(name: &str) -> char {
    name.chars().next().unwrap_or('?')
}
