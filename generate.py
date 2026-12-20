"""Regenerate the embedded search catalog from HL7 release bundles."""
import json, re, urllib.request

def bundle(v, name):
    with urllib.request.urlopen(f'https://hl7.org/fhir/{v}/{name}.json') as f:
        return [e['resource'] for e in json.load(f)['entry']]

catalog = {}
for v in ['STU3','R4','R5']:
    types = catalog[v.lower()] = {r['type']: {} for r in bundle(v,'profiles-resources')
        if r['resourceType']=='StructureDefinition' and r['kind']=='resource' and not r['abstract']}
    for r in bundle(v,'search-parameters'):
        code = r['code']
        if code in ['phonetic','deceased'] or r['type'] in ['composite','special']: continue
        for expr in r.get('expression','').split('|'):
            expr = expr.strip()
            if expr.startswith('(') and expr.endswith(')'): expr = expr[1:-1]
            expr = re.sub(r"\.where\(system\s*=\s*'(email|phone)'\)$",'',expr)
            expr = re.sub(r'\.where\(resolve\(\) is Patient\)$','',expr)
            expr = re.sub(r'(?:\.(?:as|ofType)\((\w+)\)| as (\w+))',lambda m:(m[1] or m[2])[0].upper()+(m[1] or m[2])[1:],expr)
            if not re.fullmatch(r'\w+(?:\.\w+)+',expr): continue
            base,path = expr.split('.',1)
            if base in types and base in r['base']:
                spec = types[base].setdefault(code,[r['type']])
                if path not in spec: spec.append(path)
    print(v,len(types),sum(map(len,types.values())))
with open('catalog.json','w') as f:
    json.dump(catalog,f,sort_keys=True,separators=(',',':'))
