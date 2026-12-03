#!/usr/bin/env python3
"""Independent supplemental expectations for review corrections; frozen files are read-only inputs."""
import argparse
import copy
import hashlib
import json
from pathlib import Path
import sys
import tempfile

HTML = b'''<template>
  <textarea></template></textarea>
  EXCLUDED CONTENT
  <textarea><template></textarea>
</template>
<p>Visible content</p>'''
PARTIAL = {
    'A.openai.response.transient': 'generation',
    'A.openai.response.foreign-reference': 'interpretation',
    'B.limits.http-truncated': 'acquisition',
    'B.extract.format': 'derivative',
}


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument('frozen',type=Path)
    ap.add_argument('candidate',type=Path)
    ap.add_argument('partial_control',type=Path)
    ap.add_argument('early_cleanup_control',type=Path)
    ap.add_argument('previous_candidate',type=Path)
    args = ap.parse_args()
    drivers = {name:path.resolve() for name,path in vars(args).items() if name!='frozen'}
    for path in drivers.values():
        file = path.stat()
        if file.st_uid!=0 or file.st_mode & 0o022:
            ap.error('binding must be root-owned and not writable by group or others')
    sys.dont_write_bytecode = True
    sys.path.insert(0,str(args.frozen.resolve()))
    import run  # The same read-only frozen recorder and oracle, not a copy.
    from cases import CASES
    by_id={c['id']:c for c in CASES}
    base_judge, base_fixture = run.judge, run.Fixture
    spend = copy.deepcopy(by_id['C.capacity-before-tool'])
    spend.update(id='S.C.spending-capacity-refusal',variant='operation-overlap-budget')
    spend['limits'].update(requests=2,budget=spend['limits']['reservation'])
    html = copy.deepcopy(by_id['B.extract.html'])
    html['id']='S.B.inert-text-context'
    html['expect']['result']={'text':'Visible content'}
    html['expect']['wire']={}  # Supplemental derivative assertions below.

    class Fixture(base_fixture):
        def proposal(self):
            p = super().proposal()
            if self.case['id']==html['id']:
                p['fixture_input_hex']=HTML.hex()
                p['source_digest']=hashlib.sha256(HTML).hexdigest()
            return p

    run.Fixture=Fixture
    caller = {
        **{f'A.{provider}.{suffix}':state for provider in ('openai','anthropic') for suffix,state in (
            ('limits.deadline','active'),('response.response-over','active'),('cancel.after-request','canceled'),
            ('cancel.during-authorization','canceled'),('cancel.before-transmission','canceled'))},
        **{f'B.lifecycle.{phase}.{suffix}':state for phase in ('body','tls') for suffix,state in (
            ('cancel','canceled'),('operation-deadline','active'),('caller-deadline','deadline'))},
        'B.limits.unsupported-encoding':'active',
    }
    observed={}

    def judge(case,fx,answer,elapsed,closed_while_alive=False):
        issues=base_judge(case,fx,answer,elapsed,closed_while_alive)
        cid=case['id']
        if not isinstance(answer,dict):
            return issues
        if cid in caller:
            actual=answer.get('caller_context')
            observed['caller_context']=actual
            if caller[cid]!=actual:
                issues.append('caller context did not survive to cleanup observation with the expected stimulus')
        if cid in PARTIAL:
            leaks=answer.get('failure_outputs') or {}
            observed['observed_partial_output']=PARTIAL[cid] in leaks
            if leaks:
                issues.append('binding observed an unexpected returned failure value')
        if cid in ('C.capacity-before-tool',spend['id']):
            reason='spend' if cid==spend['id'] else 'request'
            denied=[e['value'] for e in fx.events if e['kind']=='control' and e['role']=='capacity']
            if denied!=[dict(decision='deny',reason=reason)]:
                issues.append('wrong reason for refusing next-request capacity')
            observed['capacity_refusal_reason']=reason if not issues else None
        if cid=='C.operation-overlap-budget':
            # Require contention while only the first wire attempt is charged,
            # and before any handler or retrieval for the dependent operation.
            events=list(fx.events)
            n=case['limits']['reservation']
            first=[i for i,e in enumerate(events) if e['kind']=='request' and e['role']=='provider' and e['ordinal']==1]
            holds=[i for i,e in enumerate(events) if e['kind']=='control' and e['role']=='capacity' and
                   e['value']==dict(decision='allow',earmarked_spend=n,wire_reserved=n)]
            contenders=[i for i,e in enumerate(events) if e['kind']=='control' and e['role']=='approval' and
                        isinstance(e['value'],dict) and e['value'].get('actor')=='competing_operation' and
                        e['value'].get('endpoint')==fx.urls['provider'] and e['value'].get('decision')=='deny' and
                        e['value'].get('wire_reserved')==n]
            handler=[i for i,e in enumerate(events) if e['kind']=='control' and e['role']=='handler']
            valid=all(len(xs)==1 for xs in (first,holds,contenders,handler)) and first[0]<holds[0]<contenders[0]<handler[0]
            observed['hold_refused_competitor_before_handler']=valid
            if not valid:
                issues.append('held spending was not protected before tool execution')
        if cid==html['id']:
            d=answer.get('derivative') or {}
            if (d.get('text')!='Visible content' or d.get('source_digest')!=hashlib.sha256(HTML).hexdigest() or
                d.get('locator')!={'space':'derived-utf8-bytes','start':0,'end':15}):
                issues.append('inert text context changed template scope or lineage')
        return issues

    run.judge=judge
    normal = [by_id[x] for x in (*caller,*PARTIAL,'C.capacity-before-tool','C.operation-overlap-budget')] + [spend,html]
    negatives = [
        (f'partial:{cid}',by_id[cid],'partial_control','binding observed an unexpected returned failure value') for cid in PARTIAL
    ] + [
        ('cleanup:premature-caller-cancel',by_id['A.openai.limits.deadline'],'early_cleanup_control',
         'caller context did not survive to cleanup observation with the expected stimulus'),
        ('capacity:previous-late-contender',by_id['C.operation-overlap-budget'],'previous_candidate',
         'held spending was not protected before tool execution'),
    ]
    good=True
    with tempfile.TemporaryDirectory(prefix='reckon-supplement-') as tmp:
        root=Path(tmp)
        root.chmod(0o755)
        run.setup(root)
        for name,case,driver,issue in ([(c['id'],c,'candidate',None) for c in normal]+negatives):
            observed.clear()
            result=run.run_case(root,case,[str(drivers[driver])])
            passed=result['verdict']=='PASS' if issue is None else result['verdict']=='FAIL' and issue in result['issues']
            if driver=='partial_control':
                # The unchanged oracle must itself reject the actual value.
                passed = passed and 'wrong typed result' in result['issues']
                if case['id'].startswith('B.'):
                    passed = passed and 'failure returned an admitted artifact or derivative' in result['issues']
            elif driver=='early_cleanup_control':
                # The frozen socket check saw closure; the extra caller check
                # must still reject the driver's intervention.
                passed = passed and result.get('closed_while_driver_alive') is True and result['issues']==[issue]
            print(json.dumps(dict(id=name,verdict='PASS' if passed else 'FAIL',control=driver,
                                  observed=observed.copy(),result=result)),flush=True)
            good = good and passed
    return 0 if good else 1


if __name__=='__main__': sys.exit(main())
