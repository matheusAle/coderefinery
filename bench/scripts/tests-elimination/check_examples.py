"""Look up each hand-checked example of examples.json in a run's refine outputs, by its short id.
Prints, per example: present (the finding is still reported), left out (refine's reason) or GONE,
and for a GONE one the findings that now mention the same test (to re-identify a moved finding).
usage: python3 -I check_examples.py [repo...]      (env.sh sourced: $TESTS_RUN)
"""
import json, os, sys

S = os.path.dirname(os.path.abspath(__file__))
RUNS = os.environ['TESTS_RUN']
examples = json.load(open(f'{S}/examples.json'))
ROOT = os.environ.get('REPO_ROOT', os.path.dirname(os.path.dirname(os.path.dirname(S))))
# run_dir is relative to the folder that holds .local (as assemble.py)
ROOT = os.path.dirname(os.environ['REPO_LOCAL']) if os.environ.get('REPO_LOCAL') else ROOT
extra = json.load(open(f'{S}/extra.json'))
n = 0
for repo, exs in examples.items():
    if sys.argv[1:] and repo not in sys.argv[1:]:
        n += len(exs)
        continue
    fs, lo, alls = {}, {}, []
    for name in ('refine.json', 'refine-dups.json'):
        rd = os.path.join(ROOT, extra[repo]['run_dir']) if isinstance(extra.get(repo), dict) and extra[repo].get('run_dir') else RUNS
        p = f'{rd}/{repo}/tests/{repo}/{name}'
        if not os.path.exists(p):
            continue
        j = json.load(open(p))
        for f in j['findings']:
            fs[f['short']] = f
            alls.append(f)
        for why, ids in ((j['sections'].get('kills') or {}).get('left_out') or {}).items():
            for i in ids:
                lo[i] = why
    for e in exs:
        n += 1
        if not fs:
            print(f"{n:2} {repo:11} {e['finding']:14} {e['verdict']:14} no data")
            continue
        f = fs.get(e.get('short'))
        test = e['test'].split(' (')[0]
        state = 'present' if f else ('left out: ' + lo[test] if test in lo else 'GONE')
        print(f"{n:2} {repo:11} {e['finding']:14} {e['verdict']:14} {state:10} {e.get('short')} {e['test'][:80]}")
        if not f:
            for g in alls:
                if test in json.dumps(g.get('detail')) or test in g.get('key', ''):
                    print(f"     now: {g['kind']} {g['short']} {json.dumps(g.get('detail'))[:220]}")
