#!/usr/bin/env python3
"""List Laravel columns and tables with no PocketBase field of the same name.

Run from the repository root with PyYAML. A line is a question, not a defect:
the column may be renamed, kept in JSON, replaced, or out of scope.
"""
import re,glob,yaml
tabs={}
for f in sorted(glob.glob('old/database/migrations/*.php')):
    s=open(f).read().split('function down')[0]
    for m in re.finditer(r"Schema::(create|table)\('(\w+)'",s):
        nxt=s.find('Schema::',m.end()); body=s[m.end():nxt if nxt>0 else None]
        for c in re.findall(r"\$table->(?!index|unique|dropColumn|foreign\(|primary|dropIndex|dropUnique|dropForeign|renameColumn|fullText)\w+\('(\w+)'",body): tabs.setdefault(m[2],set()).add(c)
        for c in re.findall(r"dropColumn\(\[?'(\w+)'",body): tabs.get(m[2],set()).discard(c)
go=open('internal/backup/schema_fields.go').read()
gt={}
for m in re.finditer(r'"(\w+)":\s+"([^"]*)"',go): gt[m[1]]=set(w.split(':')[0] for w in m[2].split() if ':' in w)
sm=yaml.safe_load(open('migration/schema-map.yaml'))
t=sm['source_tables']
mig=''.join(open(f).read() for f in glob.glob('migrations/*.go'))
skip={'id','company_id','created_at','updated_at','deleted_at'}
for name in sorted(tabs):
    info=t.get(name) or {}
    disp=info.get('disposition')
    if not (disp or '').startswith(('collection','phase1')): continue
    tgt=info.get('target') or name
    if tgt not in gt:
        ex=f'"{tgt}"' in mig
        print('TABLE',name,'->',tgt,'exists-unbacked' if ex else 'MISSING');
        continue
    miss=[c for c in sorted(tabs[name]-skip) if c not in gt[tgt] and re.sub(r'_id$','',c) not in gt[tgt]]
    if miss: print(name,'->',tgt,miss)
