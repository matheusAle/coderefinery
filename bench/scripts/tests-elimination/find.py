"""Print refine findings (and the kills row) mentioning a substring: python3 -I find.py refine.json SUBSTR [kind]"""
import json, sys
d = json.load(open(sys.argv[1])); sub = sys.argv[2]; kind = sys.argv[3] if len(sys.argv) > 3 else None
for t in d['sections'].get('kills', {}).get('tests', []):
    if sub in t['id']:
        print('ROW', json.dumps(t))
for f in d['findings']:
    if kind and f['kind'] != kind:
        continue
    s = json.dumps(f)
    if sub in s:
        print(f['kind'], f.get('short'), json.dumps(f.get('detail'))[:600])
