"""Build bench/results/tests-elimination.json from a test-elimination run's measured outputs.

Inputs ($TESTS_RUN = the run directory, default .local/bench-tests/runs-final; this directory = S):
  $TESTS_RUN/<repo>/tests-summary.json   bench tests (bench/run.sh tests, through lane.sh)
  $TESTS_RUN/<repo>/results.jsonl        bench run timings (tests-*, tests-assay, tests-impact)
  $TESTS_RUN/<repo>/tests/<repo>/{refine,refine-group,refine-dups,assay}.json
  $TESTS_RUN/<repo>/impact/{change.txt,measure.json}
  $TESTS_RUN/pairs.jsonl                 paired plain/per-test timings (pairs.py)
  $TESTS_RUN/VERSION                     `coderefinery version` of the measured binary
  S/examples.json     hand-checked examples: {repo: [{short, test, finding, verdict, note, vs_2026_11_07,
                      vs_2026_11_09, vs_final, vs_v0_2_0}]}; verdict "fixed" = an earlier false positive no longer reported, "not-judged" = the
                      test is now left out of the math (the detail is the example's "gone" reason)
  S/extra.json        per repo: runner, status, caveats, false_positive_classes; optionally run_dir and pairs_run_dir
                      (a repo's outputs, or its overhead pairs, from another run directory, relative to the folder holding .local);
                      _headline_note
  S/definitions.json  the definitions block
  bench/results/tests-elimination-2026-11-07.json, -2026-11-09.json, -2026-11-09-final.json, -2026-12-05-v0.2.0.json
                      the earlier runs (compared_to)
  $TESTS_RUN/engine/<repo>/compare.json  engine.sh + engine_compare.py, when present (engine_comparison)
usage: python3 -I assemble.py <generated_at> <run label>     (env.sh sourced)
"""
import json, os, re, statistics, sys

ROOT = os.environ.get('REPO_ROOT', '/Users/matheusale/workspaces/ub-mode')
RUNS = os.environ.get('TESTS_RUN', ROOT + '/.local/bench-tests/runs-final')
S = os.path.dirname(os.path.abspath(__file__))
OUT = ROOT + '/bench/results/tests-elimination.json'
PREV = {'2026-11-07': ROOT + '/bench/results/tests-elimination-2026-11-07.json',
        '2026-11-09': ROOT + '/bench/results/tests-elimination-2026-11-09.json',
        '2026-11-09-final': ROOT + '/bench/results/tests-elimination-2026-11-09-final.json',
        '2026-12-05-v0.2.0': ROOT + '/bench/results/tests-elimination-2026-12-05-v0.2.0.json'}
SURFACE = {'2026-11-07': '57c55a1 (old surface: test --footprints, mutate --attribute, tests, dry --tests)',
           '2026-11-09': '5e72790 (measure --per-test --mutants, assay, refine; before the fixes of 2026-11-09)',
           '2026-11-09-final': 'b93f2ed (2026-11-09 (final): the released surface, before calls, --affected and confirmKills)',
           '2026-12-05-v0.2.0': '767daac (the v0.2.0 release candidate: every kill re-run by confirmKills)'}
ORDER = ['flask', 'commons-cli', 'fzf', 'bytes', 'ts-pattern', 'ripgrep']
# run_dir / pairs_run_dir are relative to the folder that holds .local (REPO_LOCAL's parent): the output may go to
# another checkout (a worktree) than the one the run's data lives in
DATA_ROOT = os.path.dirname(os.environ['REPO_LOCAL']) if os.environ.get('REPO_LOCAL') else ROOT
RUN_DIR = {}  # repo -> run directory, from extra.json "run_dir" (relative to the repo root); default RUNS
PAIRS_DIR = {}  # repo -> run directory of its overhead pairs, extra.json "pairs_run_dir"; default its run directory


def run_of(repo):
    return RUN_DIR.get(repo, RUNS)


URLS = {}
for line in open(ROOT + '/bench/repos.txt'):
    p = line.split()
    if len(p) >= 4 and p[0] == '#tests':
        URLS[p[1]] = (p[2], p[3])


def jl(path):
    if not os.path.exists(path):
        return []
    return [json.loads(l) for l in open(path) if l.strip()]


def walls(rows, workload, warm=False):
    return [r['wall_s'] for r in rows if r['workload'] == workload and r.get('warmup', False) == warm]


def loads(rows, workload):
    return [r.get('load1') for r in rows if r['workload'] == workload and not r.get('warmup', False)]


def short_list(xs, n=3):
    xs = list(xs or [])
    return ', '.join(xs[:n]) + (f' (+{len(xs) - n})' if len(xs) > n else '')


def detail_of(f, row):
    k, d = f['kind'], f.get('detail') or {}
    if k in ('zero-kill', 'shadowed'):
        if row is None:
            return json.dumps(d)
        s = f"{row['id']} · kills {row['kills']} · unique {row['unique']} · {row['level']}{'~' if row.get('level_inferred') else ''} · runs {row['fns']} fns"
        return s + (' · shadowed by ' + short_list(row['shadowed_by']) if row['shadowed_by'] else ' · (no kills)')
    if k == 'dup-test':
        return f"DUPLICATE score={f['value']:.2f} {d['a']} {d['b']}"
    if k == 'retested':
        return f"{d['Test']} re-tests {d['Function']} · {d['Kills']} kills there, all also made by its own tests ({short_list(d.get('Own'), 2)})"
    if k == 'only-guard':
        own = short_list(d.get('Own'), 2) if d.get('Own') else 'no test targets it'
        return f"{d['Test']} is the only guard of {d['Function']} for {len(d.get('Mutants') or [])} mutant(s): {'; '.join(d.get('Labels') or [])} · its own tests: {own}"
    if k == 'same-path':
        return f"{d['A']} ~ {d['B']} · footprint {d['Jaccard']:.2f} · same {d['Kills']} kills · targets {short_list(d.get('Targets'), 3)}"
    if k == 'same-assertion':
        sites = '; '.join(f"{x['File']}:{x['Line']} {x['Test'].split('::')[-1]}" for x in (d.get('Sites') or [])[:3])
        return f"{d['Text']} · {sites} · targets {short_list(d.get('Targets'), 2)}"
    if k == 'level':
        lv = ', '.join(f'{a}: {len(b)}' for a, b in d.get('by_level', {}).items())
        return f"{d['namespace']}/{d['form']} killed at {lv} · {d['recommendation']}"
    if k == 'survivor':
        return f"{f['file']}:{f.get('line')} {d['function']} {d['op']}: {d['original']} -> {d['replacement']} survives"
    return json.dumps(d)[:300]


def example(repo, ex):
    base = {'test': ex['test'], 'finding': ex['finding'], 'short': ex.get('short'), 'verdict': ex['verdict'], 'note': ex['note'],
            'status_vs_2026_11_07': ex.get('vs_2026_11_07'), 'status_vs_2026_11_09': ex.get('vs_2026_11_09'),
            'status_vs_2026_11_09_final': ex.get('vs_final'), 'status_vs_2026_12_05_v0_2_0': ex.get('vs_v0_2_0')}
    if ex['verdict'] in ('fixed', 'not-judged'):
        base['detail'] = ex.get('gone', 'no longer reported')
        return base
    tdir = f'{run_of(repo)}/{repo}/tests/{repo}'
    found = None
    for name in ('refine.json', 'refine-dups.json', 'refine-group.json'):
        p = f'{tdir}/{name}'
        if not os.path.exists(p):
            continue
        doc = json.load(open(p))
        rows = {t['id']: t for t in (doc['sections'].get('kills') or {}).get('tests', [])}
        for f in doc['findings']:
            if f['short'] == ex['short']:
                found = (f, rows)
                break
        if found:
            break
    if not found:
        raise SystemExit(f"{repo}: no finding {ex['short']}")
    f, rows = found
    row = rows.get(f['key'].split(':', 1)[1]) if f['kind'] in ('zero-kill', 'shadowed') else None
    base['detail'] = detail_of(f, row)
    return base


def impact_of(repo, rs):
    d = f'{run_of(repo)}/{repo}/impact'
    if not os.path.exists(f'{d}/measure.json'):
        return None
    m = json.load(open(f'{d}/measure.json'))
    mod = m['sections']['modules'][0]
    im = mod.get('impact') or {}
    mut = next((l for l in mod['layers'] if l['layer'] == 'mutants'), {})
    note = mut.get('note', '')
    run = carried = None
    m_rc = re.search(r'\((\d+) run, (\d+) carried\)', note)
    if m_rc:
        run, carried = int(m_rc.group(1)), int(m_rc.group(2))
    sel = im.get('selected')
    selected = sel if isinstance(sel, int) else len(sel or [])
    wall = walls(rs, 'tests-impact')
    full = walls(rs, 'tests-mutants')
    return {
        'changed_fn': open(f'{d}/change.txt').read().strip().split(' (')[0],
        'change': open(f'{d}/change.txt').read().strip(),
        'tests_selected': selected,
        'tests_total': im.get('total'),
        'tests_ran': (sum(mod['tests'][k] for k in ('pass', 'fail', 'error', 'skip')) if im.get('fallback') or im.get('whole')
                      else im.get('ran') or sum(mod['tests'][k] for k in ('pass', 'fail', 'error'))),
        'tests_carried': im.get('carried'),
        'module_note': mod.get('note'),
        'whole_module_fallback': im.get('fallback') or im.get('whole'),
        'mutants_run': run, 'mutants_carried': carried, 'mutants_note': note,
        'wall_seconds': round(wall[-1], 2) if wall else None,
        'wall_load1': (loads(rs, 'tests-impact') or [None])[-1],
        'full_wall_seconds': round(full[-1], 2) if full else None,
        'full_load1': (loads(rs, 'tests-mutants') or [None])[-1],
        'wall_share_pct': round(100 * wall[-1] / full[-1], 1) if wall and full else None,
        'full_is': 'measure --per-test --mutants=all <sample> from an empty store (the run the impact run replaces)',
    }


def id_scope(name, prefix):
    """bench tests' scope by test id instead of file stem: Rust in-file unit tests carry no file
    (the nextest id is crate::module::tests::name), so a scope like ripgrep's `glob` (the tests in
    crates/globset/src/glob.rs) is the rows whose id starts with prefix. The same math as bench tests,
    over refine's own rows and findings."""
    def over(doc):
        rows = [t for t in doc['sections']['kills']['tests'] if t['id'].startswith(prefix)]
        ids = {t['id'] for t in rows}
        kinds = {}
        for f in doc['findings']:
            if f['kind'] in ('zero-kill', 'shadowed'):
                kinds.setdefault(f['kind'], set()).add(f['key'].split(':', 1)[1])
        zk, sh = len(ids & kinds.get('zero-kill', set())), len(ids & kinds.get('shadowed', set()))
        n = len(rows)
        return rows, ids, kinds, zk, sh, n
    d = f'{run_of(name)}/{name}/tests/{name}'
    rows, ids, kinds, zk, sh, n = over(json.load(open(f'{d}/refine.json')))
    off = ids & (kinds.get('zero-kill', set()) | kinds.get('shadowed', set()))
    dist = {'0': 0, '1': 0, '2-5': 0, '6+': 0}
    for t in rows:
        u = t['unique']
        dist['0' if u == 0 else '1' if u == 1 else '2-5' if u <= 5 else '6+'] += 1
    g = {}
    if os.path.exists(f'{d}/refine-group.json'):
        _, _, _, gzk, gsh, gn = over(json.load(open(f'{d}/refine-group.json')))
        g = {'tests_in_scope': gn, 'zero_kill': gzk, 'shadowed': gsh, 'offenders_pct': round(100 * (gzk + gsh) / gn, 1) if gn else None}
    pct = lambda x: round(100 * x / n, 1) if n else None
    return {'tests_in_scope': n, 'zero_kill': zk, 'shadowed': sh, 'zero_kill_pct': pct(zk), 'shadowed_pct': pct(sh),
            'offenders_pct': pct(zk + sh), 'unique_distribution': dist, 'cover_size': sum(1 for t in rows if t.get('in_cover')),
            'offender_seconds': round(sum(t.get('duration') or 0 for t in rows if t['id'] in off), 3), 'grouped': g or None}


def prev_repo(o, run):
    """The comparable fields of an earlier run's repo entry."""
    sc = o.get('scope') or {}
    c = {'run': run, 'coderefinery': SURFACE[run],
         'tests_total': o['tests_total'], 'tests_in_scope': sc.get('tests_in_scope'),
         'mutants_run': sc.get('mutants_run'), 'killed': sc.get('killed'), 'survived': sc.get('survived'),
         'mutate_minutes': sc.get('mutate_minutes'),
         'zero_kill': o['zero_kill'], 'shadowed': o['shadowed'], 'zero_kill_pct': o['zero_kill_pct'],
         'shadowed_pct': o['shadowed_pct'], 'offenders_pct': o['offenders_pct'],
         'grouped_offenders_pct': (o.get('grouped') or {}).get('offenders_pct'),
         'retested': o['retested'], 'only_guard': o['only_guard'], 'same_path': o['same_path'], 'same_assertion': o['same_assertion'],
         'dry_pairs': o['dry_pairs'], 'suite_seconds': o['suite_seconds'], 'offender_seconds': o['offender_seconds'],
         'footprint_overhead_pct': o['footprint_overhead_pct'],
         'false_positives': {'checked': o['false_positives']['checked'], 'count': o['false_positives']['count']},
         'status': o['status']}
    if run in ('2026-11-09', '2026-11-09-final', '2026-12-05-v0.2.0'):
        c['tests_left_out'] = o.get('tests_left_out')
        im = o.get('impact') or {}
        c['impact'] = {k: im.get(k) for k in ('tests_selected', 'tests_total', 'tests_ran', 'tests_carried', 'mutants_run',
                                              'mutants_carried', 'wall_seconds', 'full_wall_seconds', 'whole_module_fallback')} if im else None
    return c


def engine_comparison():
    """engine.sh + engine_compare.py: per repo, the same mutants scope under mirrors and schemata."""
    out = {}
    for name in ORDER:
        p = f'{RUNS}/engine/{name}/compare.json'
        if not os.path.exists(p):
            continue
        c = json.load(open(p))
        out[name] = {'cost': c.get('cost'), 'sites': c.get('sites'), 'outcome_diffs': c.get('outcome_diffs'),
                     'killer_diffs': c.get('killer_diffs'), 'notes': c.get('notes'),
                     'diffs': c.get('diffs'), 'scope': (json.load(open(f'{S}/extra.json')).get('_engine') or {}).get(name)}
    return out


def main():
    prev = {run: json.load(open(p)) for run, p in PREV.items()}
    old = {run: {r['name']: r for r in doc['repos']} for run, doc in prev.items()}
    examples = json.load(open(f'{S}/examples.json'))
    extra = json.load(open(f'{S}/extra.json'))
    for name, ex in extra.items():
        if isinstance(ex, dict) and ex.get('run_dir'):
            RUN_DIR[name] = os.path.join(DATA_ROOT, ex['run_dir'])
        if isinstance(ex, dict) and ex.get('pairs_run_dir'):
            PAIRS_DIR[name] = os.path.join(DATA_ROOT, ex['pairs_run_dir'])
    repos = []
    for name in ORDER:
        p = f'{run_of(name)}/{name}/tests-summary.json'
        if not os.path.exists(p):
            continue
        s = json.load(open(p))[0]
        rs = jl(f'{run_of(name)}/{name}/results.jsonl')
        ex = extra.get(name, {})
        fp = s.get('footprints') or {}
        t = s['timing']
        url, sha = URLS[name]
        plain_runs, pt_runs = walls(rs, 'tests-measure'), walls(rs, 'tests-per-test')
        pr = [x for x in jl(f"{PAIRS_DIR.get(name, run_of(name))}/pairs.jsonl") if x['repo'] == name]
        pair_over = [round(100 * (x['per_test_s'] / x['plain_s'] - 1), 1) for x in pr]
        pair_cpu = [round(100 * (x['per_test_cpu_s'] / x['plain_cpu_s'] - 1), 1) for x in pr if x.get('plain_cpu_s')]
        cpu_runs = lambda wl: [x['cpu_s'] for x in rs if x['workload'] == wl and not x.get('warmup')]
        has_mut = s['mutants']['run'] > 0 and not ex.get('kills_unreliable')
        if ex.get('scope_id_prefix') and has_mut:
            s.update(id_scope(name, ex['scope_id_prefix']))
            s['scope_rule'] = 'id-prefix ' + ex['scope_id_prefix']
        r = {
            'name': name, 'language': s['language'], 'runner': ex.get('runner'), 'sha': sha, 'url': url,
            'granularity': ', '.join(sorted(set((fp.get('granularity') or {}).values()))) or None,
            'tests_total': s['tests'], 'tests_left_out': s['left_out'], 'tests_flaky': s['flaky'],
            'scope': {
                'modules': s['sample'], 'rule': s.get('scope_rule') or ('all' if s['scope'] == ['all'] else 'file-map'), 'stems': s['scope'],
                'tests_in_scope': s['tests_in_scope'] if has_mut else None,
                'mutants_run': s['mutants']['run'] if s['mutants']['run'] else None, 'uncovered': s['mutants']['uncovered'],
                'killed': s['mutants']['killed'] if has_mut else None, 'survived': s['mutants']['survived'] if has_mut else None,
                'timeout': s['mutants']['timeout'], 'build': s['mutants']['build'], 'attributed': s['mutants']['attributed'],
                'mutate_minutes': round(t['mutants_s'] / 60, 1) if t.get('mutants_s') else None,
            },
            'zero_kill': s['zero_kill'] if has_mut else None, 'shadowed': s['shadowed'] if has_mut else None,
            'zero_kill_pct': s['zero_kill_pct'] if has_mut else None, 'shadowed_pct': s['shadowed_pct'] if has_mut else None,
            'offenders_pct': s['offenders_pct'] if has_mut else None,
            'unique_distribution': s.get('unique_distribution') if has_mut else None, 'cover_size': s.get('cover_size') if has_mut else None,
            'whole_suite': s.get('whole_suite'),
            'grouped': s.get('grouped') if has_mut else None,
            'same_function_levels': s.get('same_function_levels'), 'same_function_levels_keep_lower': s.get('same_function_levels_keep_lower'),
            'untested_arms': s.get('untested_arms'),
            'footprints': fp or None,
            'retested': fp.get('retested'), 'only_guard': fp.get('only_guard'),
            'same_path': fp.get('same_path'), 'same_assertion': fp.get('same_assertion'),
            'dry_pairs': s.get('dup_test_pairs'), 'dry_pairs_stubs_skipped': s.get('dup_stubs_skipped'),
            'suite_seconds': s.get('suite_seconds'), 'offender_seconds': s.get('offender_seconds') if has_mut else None,
            'test_wall_plain_s': statistics.median(x['plain_s'] for x in pr) if pr else t.get('measure_s'),
            'test_wall_footprints_s': statistics.median(x['per_test_s'] for x in pr) if pr else t.get('per_test_s'),
            'test_wall_runner_s': {'plain': t.get('measure_s'), 'per_test': t.get('per_test_s')},
            'footprint_overhead_pct': statistics.median(pair_over) if pair_over else t.get('per_test_overhead_pct'),
            'footprint_overhead_pct_range': [min(pair_over), max(pair_over)] if pair_over else None,
            'footprint_overhead_method': 'median over back-to-back pairs (measure, then measure --per-test, each from an empty store)' if pair_over else 'runner: median(per-test) / median(plain) - 1',
            'footprint_overhead_pct_runner': t.get('per_test_overhead_pct'),
            'footprint_overhead_cpu_pct': statistics.median(pair_cpu) if pair_cpu else None,
            'footprint_overhead_cpu_pct_runner': round(100 * (statistics.median(cpu_runs('tests-per-test')) / statistics.median(cpu_runs('tests-measure')) - 1), 1) if cpu_runs('tests-measure') and cpu_runs('tests-per-test') else None,
            'timing_runs': {'plain': [round(x, 2) for x in plain_runs], 'per_test': [round(x, 2) for x in pt_runs],
                            'pairs': [{'plain': round(x['plain_s'], 2), 'per_test': round(x['per_test_s'], 2), 'plain_cpu': x.get('plain_cpu_s'),
                                       'per_test_cpu': x.get('per_test_cpu_s'), 'load1': x['load1']} for x in pr]},
            'step_seconds': {k: t.get(k) for k in ('measure_s', 'per_test_s', 'mutants_s', 'refine_s', 'refine_group_s', 'refine_dups_s')},
            'assay_seconds': (walls(rs, 'tests-assay') or [None])[-1],
            'load1_range': t.get('load1'),
            'mutants_load1': (loads(rs, 'tests-mutants') or [None])[-1],
            'not_judged': s.get('not_judged'),
            'status': ex.get('status'),
            'caveats': ex.get('caveats', []),
            'impact': impact_of(name, rs),
        }
        if r['assay_seconds'] is not None:
            r['assay_seconds'] = round(r['assay_seconds'], 3)
        ws = s.get('whole_suite') or {}
        r['whole_suite_note'] = 'refine over every row: zero-kill %d, shadowed %d of %d' % (ws.get('zero_kill', 0), ws.get('shadowed', 0), s['tests'])
        if ex.get('mutation_runs'):
            r['mutation_runs'] = ex['mutation_runs']
        exs = [example(name, e) for e in examples.get(name, [])]
        r['examples'] = exs
        r['false_positives'] = {'checked': len(exs), 'count': sum(1 for e in exs if e['verdict'] == 'false-positive'),
                                'fixed': sum(1 for e in exs if e['verdict'] == 'fixed'),
                                'notes': [e['test'] + ': ' + e['note'] for e in exs if e['verdict'] == 'false-positive'],
                                'classes': ex.get('false_positive_classes', [])}
        r['compared_to'] = {run: prev_repo(old[run][name], run) for run in PREV if name in old[run]} or None
        repos.append(r)

    mutated = [r for r in repos if r['shadowed'] is not None]
    in_scope = sum(r['scope']['tests_in_scope'] for r in mutated)
    zk = sum(r['zero_kill'] for r in mutated); sh = sum(r['shadowed'] for r in mutated)

    def tot(key):
        v = [r[key] for r in repos if r.get(key) is not None]
        return sum(v) if v else None
    med = lambda key: statistics.median(r[key] for r in mutated)
    exs = [e for r in repos for e in r['examples']]
    orig = [e for e in exs if e.get('status_vs_2026_11_09') != 'new']
    final = [e for e in exs if e.get('status_vs_2026_11_09_final') != 'new']
    fp_over = lambda xs: {'checked': len(xs), 'count': sum(1 for e in xs if e['verdict'] == 'false-positive'),
                          'pct': round(100 * sum(1 for e in xs if e['verdict'] == 'false-positive') / len(xs), 1) if xs else None}
    summary = {
        'repos': len(repos), 'languages': sorted({r['language'] for r in repos}),
        'tests_total': tot('tests_total'), 'tests_in_scope': in_scope, 'zero_kill': zk, 'shadowed': sh,
        'zero_kill_pct': round(100 * zk / in_scope, 1), 'shadowed_pct': round(100 * sh / in_scope, 1),
        'offenders_pct': round(100 * (zk + sh) / in_scope, 1),
        'pct_basis': 'tests_in_scope of the repos with mutation data: ' + ', '.join(r['name'] for r in mutated),
        'retested': tot('retested'), 'only_guard': tot('only_guard'), 'same_path': tot('same_path'), 'same_assertion': tot('same_assertion'),
        'dry_pairs': tot('dry_pairs'),
        'dry_pairs_excluding_empty_stubs': tot('dry_pairs'),
        'dry_pairs_note': 'refine --only dups drops empty and disabled test bodies before pairing and pairs only what the runner runs as a test, so dry_pairs already excludes the stubs (stubs skipped: ' + str(tot('dry_pairs_stubs_skipped')) + ')',
        'suite_minutes': round(tot('suite_seconds') / 60, 2),
        'offender_minutes': round(sum(r['offender_seconds'] for r in mutated) / 60, 2),
        'mutants_run': sum(r['scope']['mutants_run'] for r in mutated),
        'mutate_minutes': round(sum(r['scope']['mutate_minutes'] for r in mutated), 1),
        'per_repo': {r['name']: {'zero_kill_pct': r['zero_kill_pct'], 'shadowed_pct': r['shadowed_pct'], 'offenders_pct': r['offenders_pct'],
                                 'grouped_offenders_pct': (r.get('grouped') or {}).get('offenders_pct') if r['shadowed'] is not None else None}
                     for r in repos},
        'medians': {'repo_zero_kill_pct': med('zero_kill_pct'), 'repo_shadowed_pct': med('shadowed_pct'),
                    'repo_offenders_pct': med('offenders_pct'),
                    'repo_footprint_overhead_pct': statistics.median(r['footprint_overhead_pct'] for r in repos if r['footprint_overhead_pct'] is not None)},
        'median_repo_shadowed_pct': med('shadowed_pct'), 'median_repo_offenders_pct': med('offenders_pct'),
        'false_positives': {'checked': len(exs), 'count': sum(1 for e in exs if e['verdict'] == 'false-positive'),
                            'real': sum(1 for e in exs if e['verdict'] == 'real'), 'plausible': sum(1 for e in exs if e['verdict'] == 'plausible'),
                            'fixed': sum(1 for e in exs if e['verdict'] == 'fixed'),
                            'over_the_34': {'checked': len(orig), 'count': sum(1 for e in orig if e['verdict'] == 'false-positive'),
                                            'pct': round(100 * sum(1 for e in orig if e['verdict'] == 'false-positive') / len(orig), 1) if orig else None},
                            'over_the_41': fp_over(final)},
        'impact': {r['name']: r['impact'] for r in repos if r['impact']},
        'headline_note': extra.get('_headline_note'),
    }
    summary['false_positives']['pct'] = round(100 * summary['false_positives']['count'] / len(exs), 1) if exs else None
    keys = ('repos', 'tests_total', 'tests_in_scope', 'zero_kill_pct', 'shadowed_pct', 'offenders_pct', 'retested', 'only_guard',
            'same_path', 'same_assertion', 'dry_pairs', 'dry_pairs_excluding_empty_stubs', 'suite_minutes', 'offender_minutes',
            'mutants_run', 'mutate_minutes', 'median_repo_shadowed_pct', 'median_repo_offenders_pct')
    summary['compared_to'] = {}
    for run, doc in prev.items():
        c = {k: doc['summary'].get(k) for k in keys}
        c['medians'] = doc['summary'].get('medians')
        c['false_positives'] = doc['summary'].get('false_positives') or doc['summary'].get('compared_to', {}).get('false_positives')
        if run == '2026-11-07':
            c['false_positives'] = {'checked': 22, 'count': 8, 'real': 9, 'plausible': 5}
        summary['compared_to'][run] = c
    defs = json.load(open(f'{S}/definitions.json'))
    doc = {'generated_at': sys.argv[1], 'run': sys.argv[2],
           'coderefinery_version': open(f'{RUNS}/VERSION').read().strip(),
           'previous': 'bench/results/tests-elimination-2026-12-05-v0.2.0.json',
           'previous_runs': ['bench/results/tests-elimination-2026-11-07.json', 'bench/results/tests-elimination-2026-11-09.json',
                             'bench/results/tests-elimination-2026-11-09-final.json',
                             'bench/results/tests-elimination-2026-12-05-v0.2.0.json'],
           'definitions': defs, 'summary': summary, 'repos': repos}
    engines = engine_comparison()
    if engines:
        doc['engine_comparison'] = engines
    with open(OUT, 'w', encoding='utf-8') as f:
        json.dump(doc, f, indent=1, ensure_ascii=False)
        f.write('\n')
    print(json.dumps({k: v for k, v in summary.items() if k not in ('impact',)}, indent=1))


if __name__ == '__main__':
    main()
