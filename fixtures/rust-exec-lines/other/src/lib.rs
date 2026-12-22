//! A crate the shapes suite never loads.

pub fn double(n: i64) -> i64 {
    n * 2
}

#[cfg(test)]
mod tests {
    #[test]
    fn doubles() {
        assert_eq!(super::double(4), 8);
    }
}
