//! Shapes: derived types beside the code that uses them.

pub mod extract;

/// A place to go back to: the position and how many diagnostics were reported.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Default)]
pub struct Mark {
    pub pos: usize,
    pub diags: usize,
}

/// What a scan found.
#[derive(Debug, Clone, PartialEq)]
pub enum Stray {
    /// A keyword that belongs to the structure around it.
    Structural(u32),
    /// Any other keyword, at this position.
    Skipped(usize),
}

pub fn classify(n: u32) -> Stray {
    if n > 10 {
        Stray::Structural(n)
    } else {
        // a comment inside the else
        Stray::Skipped(
            n as usize
                + 1,
        )
    }
}

pub fn total(m: &Mark) -> usize {
    let s = m.pos
        + m.diags;

    s * 2
}

pub fn largest<T: PartialOrd + Copy>(items: &[T]) -> Option<T> {
    let mut best = *items.first()?;
    for &x in items {
        if x > best {
            best = x;
        }
    }
    Some(best)
}

pub fn evens(limit: u32) -> Vec<u32> {
    (0..limit)
        .filter(|n| n % 2 == 0)
        .map(|n| {
            let doubled = n * 2;
            doubled / 2
        })
        .collect()
}

pub fn unused(x: i32) -> i32 {
    match x {
        0 => 1,
        _ => {
            let y = x * 3;
            y - 1
        }
    }
}

#[cfg(test)]
fn helper() -> Mark {
    Mark { pos: 1, diags: 2 }
}

#[test]
fn a_top_level_test() {
    assert_eq!(total(&helper()), 6);
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn classifies() {
        assert_eq!(classify(20), Stray::Structural(20));
        assert_eq!(classify(2), Stray::Skipped(3));
        let m = Mark { pos: 1, diags: 2 };
        assert_eq!(total(&m.clone()), 6);
    }

    #[test]
    fn finds_the_largest() {
        assert_eq!(largest(&[3, 9, 4]), Some(9));
        assert_eq!(evens(5), vec![0, 2, 4]);
    }
}
