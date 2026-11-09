"""Back-to-back footprint-overhead pairs: per repo, one warm-up pair then N pairs of
`measure [paths]` then `measure --per-test [paths]`, each from an empty store.
Appends {repo, pair, plain_s, per_test_s, plain_cpu_s, per_test_cpu_s (rusage of the waited
process tree), plain_exit, per_test_exit, load1} to $TESTS_RUN/pairs.jsonl (warm-up excluded).
usage: python3 -I pairs.py N repo...   (env.sh sourced; run after the mutation and impact runs:
it replaces the store)
"""
import json, os, resource, subprocess, sys, time

BT = os.environ['BT']
CR = os.environ['CR']
OUT = os.environ['TESTS_RUN'] + '/pairs.jsonl'
# as bench/run.sh tests_paths (flask: its examples/ are separate projects) and lane.sh (ripgrep:
# the root workspace, not the test-less fuzz/ workspace)
PATHS = {'flask': ['src'], 'ripgrep': ['crates']}


def clean(d):
    # the store only; literal relative paths, cwd = the clone
    subprocess.run("rm -f .coderefinery/coderefinery.db .coderefinery/coderefinery.db-wal .coderefinery/coderefinery.db-shm"
                   " && rm -rf .coderefinery/work .coderefinery/history", shell=True, cwd=d, check=True)


def timed(d, args):
    clean(d)
    r0 = resource.getrusage(resource.RUSAGE_CHILDREN)
    t = time.monotonic()
    p = subprocess.run([CR] + args, cwd=d, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    w = time.monotonic() - t
    r1 = resource.getrusage(resource.RUSAGE_CHILDREN)
    cpu = (r1.ru_utime - r0.ru_utime) + (r1.ru_stime - r0.ru_stime)
    return w, p.returncode, cpu


n = int(sys.argv[1])
for repo in sys.argv[2:]:
    d = f'{BT}/repos/{repo}'
    paths = PATHS.get(repo, [])
    for i in range(n + 1):
        load = round(os.getloadavg()[0], 2)
        a, ea, ca = timed(d, ['measure'] + paths)
        b, eb, cb = timed(d, ['measure', '--per-test'] + paths)
        rec = {'repo': repo, 'pair': i, 'warmup': i == 0, 'plain_s': round(a, 3), 'per_test_s': round(b, 3),
               'plain_cpu_s': round(ca, 3), 'per_test_cpu_s': round(cb, 3),
               'plain_exit': ea, 'per_test_exit': eb, 'load1': load, 'load1_end': round(os.getloadavg()[0], 2)}
        print(json.dumps(rec), flush=True)
        if i > 0:
            with open(OUT, 'a') as f:
                f.write(json.dumps(rec) + '\n')
