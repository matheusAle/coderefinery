pub struct Calc {
    limit: i64,
}

impl Calc {
    pub fn new(limit: i64) -> Self {
        Calc { limit }
    }

    pub fn add(&self, a: i64, b: i64) -> i64 {
        let sum = a + b;
        if sum > self.limit {
            self.limit
        } else {
            sum
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn caps_at_the_limit() {
        assert_eq!(Calc::new(5).add(4, 4), 5);
    }
}
