package dry

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestChangedTestFilesAreTrackedUnderTests(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	for path, want := range map[string]bool{
		"tests/test_a.py": true, "src/a.py": true, "src/a_test.go": true, "target/a.py": false, "README.md": false,
	} {
		if got := trackedSource(filepath.Join(root, path), root, hasLanguage); got != want {
			t.Errorf("%s: %v", path, got)
		}
	}
}

func TestTestCandidatesAreWhatTheRunnerRunsAsATest(t *testing.T) {
	for _, c := range []struct {
		language, path, text string
		want                 [][2]int // start, end lines
	}{
		{"go", "a_test.go", "package a\n\nfunc TestA(t *testing.T) {\n\tf()\n}\n\nfunc helper() {\n\tf()\n}\n\nfunc Testify() {\n\tf()\n}\n\nfunc (s *S) TestB() {\n\tf()\n}\n\nfunc BenchmarkA(b *testing.B) {\n\tf()\n}\n",
			[][2]int{{3, 5}, {15, 17}}},
		{"python", "tests/test_a.py", "def test_a():\n    f()\n\ndef make():\n    f()\n\nclass TestX:\n    def test_b(self):\n        f()\n\n    def setup(self):\n        f()\n",
			[][2]int{{1, 2}, {8, 9}}},
		{"java", "ATest.java", "class ATest {\n  @Test\n  void a() { f(); }\n  @ParameterizedTest\n  void b() { f(); }\n  void helper() { f(); }\n  public void testOld() { f(); }\n}\n",
			[][2]int{{2, 3}, {4, 5}, {7, 7}}},
		{"rust", "tests/a.rs", "#[test]\nfn a() {\n    f();\n}\n\nfn helper() {\n    f();\n}\n\n#[tokio::test]\n// why\nasync fn b() {\n    f();\n}\n\n#[cfg(test)]\nmod tests {\n    #[test]\n    #[should_panic]\n    fn c() {\n        f();\n    }\n}\n",
			[][2]int{{2, 4}, {12, 14}, {20, 22}}},
		{"typescript", "a.test.ts", "const helper = () => {\n  f();\n};\ndescribe('d', () => {\n  it('a', () => {\n    f();\n  });\n  test.each([1])('b %i', function (n) {\n    f(n);\n  });\n  it.skip('c', () => {\n    f();\n  });\n  xit('d', () => {\n    f();\n  });\n});\n",
			[][2]int{{5, 7}, {8, 10}}},
		{"clojure", "test/a_test.clj", "(ns a-test)\n\n(deftest a\n  (is (= 1 (f))))\n\n(defn helper []\n  (f))\n",
			[][2]int{{3, 4}}},
	} {
		cands, _, err := TestCandidates(c.language, c.text, c.path)
		if err != nil {
			t.Fatal(err)
		}
		var got [][2]int
		for _, x := range cands {
			got = append(got, [2]int{x.StartLine, x.EndLine})
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.language, got, c.want)
		}
	}
	// smoke: the case titles name the TypeScript cases, describe first
	titles := TestTitles("typescript", "describe('d', () => {\n  it('a', () => {\n    f();\n  });\n});\n", "a.test.ts")
	if !reflect.DeepEqual(titles, map[[2]int][]string{{2, 4}: {"d", "a"}}) {
		t.Errorf("titles %v", titles)
	}
}
