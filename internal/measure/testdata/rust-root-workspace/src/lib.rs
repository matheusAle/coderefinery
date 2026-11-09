pub fn greet(name: &str) -> String {
    util::shout(&format!("hi {name}"))
}

#[cfg(test)]
mod tests {
    #[test]
    fn greets() {
        assert_eq!(super::greet("bo"), "HI BO");
    }
}
