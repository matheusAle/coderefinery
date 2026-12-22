//! Pulls the fields out of a record line.

/// A parsed record.
#[derive(Debug, PartialEq)]
pub struct Record {
    pub key: String,
    pub value: i64,
}

/// Splits `key=value`; None when there is no `=` or the value is not a number.
pub fn parse(line: &str) -> Option<Record> {
    let (key, value) = line.split_once('=')?;
    let value = value
        .trim()
        .parse::<i64>()
        .ok()?;
    Some(Record {
        key: key.trim().to_string(),
        value,
    })
}

pub fn parse_all(text: &str) -> Vec<Record> {
    text.lines().filter_map(parse).collect()
}

#[cfg(test)]
pub(crate) mod tests {
    use super::*;

    pub(crate) fn sample() -> &'static str {
        "a = 1\nb=two\nc= 3\n"
    }

    #[test]
    fn parses_the_numeric_records() {
        let got = parse_all(sample());
        assert_eq!(got.len(), 2);
        assert_eq!(got[0], Record { key: "a".into(), value: 1 });
    }

    #[test]
    fn rejects_a_line_without_equals() {
        assert_eq!(parse("nothing"), None);
    }
}
