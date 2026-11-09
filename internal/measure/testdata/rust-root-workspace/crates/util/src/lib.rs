pub fn shout(s: &str) -> String {
    if s.is_empty() {
        return String::new();
    }
    s.to_uppercase()
}

#[cfg(test)]
mod tests {
    #[test]
    fn shouts() {
        assert_eq!(super::shout("a"), "A");
    }
}
