"""Verdict parity and cost of an engine comparison (engine.sh): per repo, every mutation site of the
mirrors run against the schemata run, from their `export --json`, and each run's wall / CPU / peak disk /
builds.
A site is (file, line, start byte, end byte, op, original, replacement); its verdict is (outcome,
sentinel, narrowed) and its killers the sorted killed_by. Prints a summary and every difference.
usage: python3 -I engine_compare.py <repo>...      (env.sh sourced: $TESTS_RUN)
Writes $TESTS_RUN/engine/<repo>/compare.json.
"""
import json, os, sys

RUNS = os.environ['TESTS_RUN']


def mutants(doc):
    """Every mutants row of an export, wherever the layers sit."""
    out = []

    def walk(x):
        if isinstance(x, dict):
            for k, v in x.items():
                if k == 'mutants' and isinstance(v, list) and (not v or isinstance(v[0], dict) and 'outcome' in v[0]):
                    out.extend(v)
                else:
                    walk(v)
        elif isinstance(x, list):
            for v in x:
                walk(v)
    walk(doc)
    return out


def notes(doc):
    found = []

    def walk(x):
        if isinstance(x, dict):
            if x.get('layer') == 'mutants' and 'note' in x:
                found.append(x['note'])
            for v in x.values():
                walk(v)
        elif isinstance(x, list):
            for v in x:
                walk(v)
    walk(doc)
    return found


def key(m):
    return (m['file'], m['line'], m['start_byte'], m['end_byte'], m['op'], m['original'], m['replacement'])


def cost(d, engine, results):
    o = f'{d}/{engine}'
    r = next((x for x in results if x['workload'] == f'engine-{engine}' and not x.get('warmup')), None)
    peak = 0
    if os.path.exists(f'{o}/disk.txt'):
        for line in open(f'{o}/disk.txt'):
            p = line.split()
            if len(p) == 3:
                peak = max(peak, int(p[1]) + int(p[2]))
    go = [l.split()[2:] for l in open(f'{o}/go.log')] if os.path.exists(f'{o}/go.log') else []
    go_test = [a for a in go if a[:1] == ['test']]
    rustc = [l.split() for l in open(f'{o}/rustc.log')] if os.path.exists(f'{o}/rustc.log') else []
    return {
        'wall_s': r and round(r['wall_s'], 1), 'cpu_s': r and round(r['cpu_s'], 1), 'load1': r and r.get('load1'),
        'exit': r and r.get('exit'), 'peak_disk_mb': round(peak / 1024, 1),
        'go_test_runs': len(go_test), 'go_test_c_builds': sum(1 for a in go_test if '-c' in a),
        'go_invocations': len(go),
        'cargo_builds': len({c for c, _ in (x[:2] for x in rustc if len(x) >= 2) if c != '-'}), 'rustc_runs': len(rustc),
    }


for repo in sys.argv[1:]:
    d = f'{RUNS}/engine/{repo}'
    results = [json.loads(l) for l in open(f'{d}/results.jsonl') if l.strip()] if os.path.exists(f'{d}/results.jsonl') else []
    docs = {e: json.load(open(f'{d}/{e}/export.json')) for e in ('mirrors', 'schemata') if os.path.exists(f'{d}/{e}/export.json')}
    rows = {e: {key(m): m for m in mutants(doc) if not m.get('carried')} for e, doc in docs.items()}
    out = {'repo': repo, 'cost': {e: cost(d, e, results) for e in docs}, 'notes': {e: notes(doc) for e, doc in docs.items()}}
    if len(rows) == 2:
        a, b = rows['mirrors'], rows['schemata']
        diffs = []
        for k in sorted(set(a) | set(b), key=lambda k: (k[0], k[2], k[4], k[6])):
            x, y = a.get(k), b.get(k)
            if x is None or y is None:
                diffs.append({'site': k, 'only_in': 'mirrors' if y is None else 'schemata'})
                continue
            vx, vy = (x['outcome'], x['sentinel'], x['narrowed']), (y['outcome'], y['sentinel'], y['narrowed'])
            kx, ky = sorted(x['killed_by'] or []), sorted(y['killed_by'] or [])
            if vx != vy or kx != ky:
                diffs.append({'site': k, 'mirrors': vx, 'schemata': vy,
                              'killers_only_mirrors': sorted(set(kx) - set(ky)), 'killers_only_schemata': sorted(set(ky) - set(kx)),
                              'killers': [len(kx), len(ky)]})
        count = lambda rs, o: sum(1 for m in rs.values() if m['outcome'] == o)
        out['sites'] = {e: {'total': len(rs), 'killed': count(rs, 'killed'), 'survived': count(rs, 'survived'),
                            'uncovered': count(rs, 'uncovered'),
                            'timeout': sum(1 for m in rs.values() if m['sentinel'] == '<timeout>'),
                            'build': sum(1 for m in rs.values() if m['sentinel'] == '<build>')} for e, rs in rows.items()}
        out['outcome_diffs'] = sum(1 for x in diffs if 'mirrors' in x and x['mirrors'] != x['schemata']) + sum(1 for x in diffs if 'only_in' in x)
        out['killer_diffs'] = sum(1 for x in diffs if 'mirrors' in x and x['mirrors'] == x['schemata'])
        out['diffs'] = diffs
    json.dump(out, open(f'{d}/compare.json', 'w'), indent=1, default=list)
    print(json.dumps({k: v for k, v in out.items() if k != 'diffs'}, indent=1, default=list))
    for x in out.get('diffs', []):
        print(json.dumps(x, default=list))
