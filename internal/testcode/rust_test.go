package testcode

import (
	"reflect"
	"testing"
)

func TestRustTestSpansAreTheTestOnlyItems(t *testing.T) {
	src := `#[cfg(test)]
fn helper() -> i64 {
    0
}

/// doc
#[derive(Debug)]
#[cfg(all(test, feature = "x"))]
struct Fixture;

#[cfg(any(test, feature = "x"))]
pub fn shared() {}

#[cfg(not(test))]
pub fn real() {}

pub struct Counter;

impl Counter {
    pub fn count(&self) -> i64 {
        1
    }

    #[cfg(test)]
    fn reset(&self) {}
}

#[test]
fn top_level() {}

mod inner {
    #![cfg(test)]
    fn x() {}
}

#[cfg(test)]
mod tests {
    #[tokio::test]
    async fn counts() {}
}
`
	want := [][2]int{{1, 4}, {7, 9}, {24, 25}, {28, 29}, {31, 34}, {36, 40}}
	if got := RustTestSpans(src); !reflect.DeepEqual(got, want) {
		t.Fatalf("RustTestSpans = %v, want %v", got, want)
	}
	whole := "#![cfg(test)]\n\nfn a() {}\n\nfn b() {}\n"
	if got := RustTestSpans(whole); !reflect.DeepEqual(got, [][2]int{{1, 5}}) {
		t.Errorf("an inner #![cfg(test)] makes the file test code: %v", got)
	}
	if got := RustTestSpans("pub fn count() -> i64 {\n    1\n}\n"); got != nil {
		t.Errorf("smoke: a file without test code has no spans: %v", got)
	}
}

// extractLike is pdfxray's xtask extract.rs in small: source, then a
// `#[cfg(test)] pub(crate) mod tests` holding a helper and the tests.
const extractLike = `pub fn parse(line: &str) -> Option<i64> {
    line.trim().parse().ok()
}

#[cfg(test)]
pub(crate) mod tests {
    pub(crate) fn sample() -> &'static str {
        "1"
    }

    #[test]
    fn parses() {
        assert_eq!(super::parse(sample()), Some(1));
    }
}

mod tests_support {
    #[test]
    fn t() {}
}

mod tests {
    pub fn plain() {}
}
`

func TestRustTestCodeIsTheTestItemsAndEveryTestsModule(t *testing.T) {
	want := [][2]int{{5, 15}, {18, 19}, {22, 24}}
	got := RustTestCode(extractLike)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("RustTestCode = %v, want %v", got, want)
	}
	for line, test := range map[int]bool{1: false, 2: false, 5: true, 7: true, 15: true, 17: false, 19: true, 23: true} {
		if In(got, line) != test {
			t.Errorf("In(line %d) = %v, want %v", line, !test, test)
		}
	}
	// a file the parser rejects keeps every line (RustTestSpans makes it test code whole)
	broken := "#[cfg(test)]\nmod tests {\n"
	if got := RustTestCode(broken); got != nil {
		t.Errorf("an unparsable file has test code %v", got)
	}
	if got := RustTestSpans(broken); !reflect.DeepEqual(got, [][2]int{{1, 3}}) {
		t.Errorf("smoke: impact still reads an unparsable file as test code whole: %v", got)
	}
}
