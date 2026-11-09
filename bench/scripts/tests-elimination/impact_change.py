"""Scripted one-function change for the impact demo of a test-elimination run (lane.sh).

usage: python3 -I impact_change.py <repo> <clone dir>
Renames one local variable inside one function of a sampled file (behaviour-preserving),
on a fixed line range of the pinned SHA, and fails unless the expected number of
occurrences changed. Prints the changed function as `file#function`.
"""
import re, sys

CHANGES = {
    # repo: (file, first line, last line, pattern, replacement, expected count, function)
    "flask": ("src/flask/helpers.py", 391, 399, r"\bflashes\b", "messages", 8, "flask.helpers/get_flashed_messages"),
    "commons-cli": ("src/main/java/org/apache/commons/cli/CommandLine.java", 510, 519, r"\bvalues\b", "collected", 4,
                    "org.apache.commons.cli.CommandLine/getOptionValues(Option)"),
    "fzf": ("src/history.go", 59, 63, r"(?<!\.)\blines\b", "kept", 6, "src/(*History).append"),
    "bytes": ("src/bytes.rs", 380, 385, r"\bret\b", "out", 5, "bytes::Bytes::slice"),
    "ts-pattern": ("src/is-matching.ts", 62, 63, r"\bvalue\b", "subject", 2, "src/is-matching.ts#isMatching"),
    "ripgrep": ("crates/globset/src/glob.rs", 348, 353, r"\blit\b", "text", 4, "globset::glob::Glob::literal"),
}

repo, root = sys.argv[1], sys.argv[2]
path, first, last, pat, rep, want, fn = CHANGES[repo]
full = f"{root}/{path}"
lines = open(full, encoding="utf-8").read().split("\n")
n = 0
for i in range(first - 1, last):
    lines[i], k = re.subn(pat, rep, lines[i])
    n += k
if n != want:
    sys.exit(f"{repo}: expected {want} replacements of {pat} in {path}:{first}-{last}, got {n}")
open(full, "w", encoding="utf-8").write("\n".join(lines))
print(f"{path}#{fn} ({n} occurrences of {pat} -> {rep})")
