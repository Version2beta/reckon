#!/usr/bin/env python3
"""Run/calibrate the same per-case oracle; no acceptance without a reviewed binding."""
import argparse
import collections
import json
import os
from pathlib import Path
import signal
import subprocess
import sys
import tempfile
import time
from urllib.parse import urlsplit

from accept import Fixture, setup, data, digest, now_ms, PROVIDER_PATH, USER, STOP, BUFFER, PUBLIC
from cases import (BASE, CASES, LIMITS, TEXT, INSTRUCTIONS, PAYLOADS, PROJECTION_CONTEXT,
                   UNRELATED, CALLBACK_ERROR, SECRET, EXTRACTED, TARGET)


def equal(a,b):
    # JSON types matter (true is not the number 1).
    return data(sort(a)) == data(sort(b))


def sort(x):
    if isinstance(x,dict): return {k:sort(v) for k,v in sorted(x.items())}
    if isinstance(x,list): return [sort(v) for v in x]
    return x


def unique_object(pairs):
    result = {}
    for key,value in pairs:
        if key in result: raise ValueError('duplicate JSON key')
        result[key] = value
    return result


def parse(content):
    return json.loads(content,object_pairs_hook=unique_object)


def text_content(value, kind='text'):
    if isinstance(value,str): return value
    if isinstance(value,list) and len(value)==1:
        block = value[0]
        if (isinstance(block,dict) and block.keys()=={'type','text'} and
                block['type']==kind and isinstance(block['text'],str)):
            return block['text']
    raise ValueError('unexpected text blocks')


def schema_order(value):
    if not isinstance(value,dict): return value
    return {k:sorted(v,key=data) if k in ('enum','required') and isinstance(v,list) else schema_order(v)
            for k,v in value.items()}


def check_payload(require, body, provider, profile, limit):
    if provider=='openai':
        require(body.keys() <= {'model','instructions','input','max_output_tokens','reasoning','text','stream','store','service_tier'},
                'unexpected provider fields, capabilities, or continuation')
        require(equal(body.get('reasoning'),{'effort':'low'}) and body.get('store') is False and
                body.get('service_tier','default')=='default','wrong provider-specific settings')
        cap, messages, instruction, wrapper = 'max_output_tokens',body.get('input'),body.get('instructions'),body.get('text')
        kind, output = 'input_text',wrapper
    else:
        require(body.keys() <= {'model','system','messages','max_tokens','thinking','output_config','stream'},
                'unexpected provider fields, capabilities, or continuation')
        wrapper = body.get('output_config')
        require(equal(body.get('thinking'),{'type':'adaptive'}) and isinstance(wrapper,dict) and
                wrapper.get('effort')=='low','wrong provider-specific settings')
        cap, messages, instruction = 'max_tokens',body.get('messages'),body.get('system')
        kind, output = 'text',wrapper
    require(equal(body.get(cap),limit),'wrong requested provider output token ceiling')
    require(body.get('model')=='fixture-model' and body.get('stream',False) is False,'changed model or streaming setting')
    try:
        require(text_content(instruction)==INSTRUCTIONS,'trusted instructions changed')
    except ValueError:
        require(False,'trusted instructions changed')
    try:
        if provider=='openai' and isinstance(messages,str):
            context = messages
        else:
            if not isinstance(messages,list) or len(messages)!=1: raise ValueError
            message = messages[0]
            if (not isinstance(message,dict) or message.keys()-{'role','content'}-({'type'} if provider=='openai' else set()) or
                    message.get('type','message')!='message' or message.get('role')!='user'):
                raise ValueError
            context = text_content(message.get('content'),kind)
        require(equal(parse(context),profile['context']),'selected context or source selection differs')
    except (ValueError,TypeError):
        require(False,'selected context or source selection differs')
    fmt = output.get('format') if isinstance(output,dict) else None
    keys = {'format'} if provider=='openai' else {'format','effort'}
    fmt_keys = {'type','schema','name','strict'} if provider=='openai' else {'type','schema'}
    require(isinstance(output,dict) and output.keys()<=keys and isinstance(fmt,dict) and fmt.keys()<=fmt_keys and
            fmt.get('type')=='json_schema' and fmt.get('strict',True) is True and fmt.get('name','result')=='result' and
            equal(schema_order(fmt.get('schema')),schema_order(profile['schema'])),'closed output schema differs')


def check_controlled_release(require,wire,fx,events):
    def positions(kind,role):
        return [(i,e.get('value')) for i,e in enumerate(events) if e['kind']==kind and e['role']==role]

    def one(kind,role):
        values = positions(kind,role)
        return values[0][0] if len(values)==1 else None

    sent = positions('request','provider')
    projection = positions('control','projection')
    second_role = 'other' if wire.get('integrated_release') else 'provider'
    if projection:
        decision = wire.get('decisions',{}).get('projection','allow')
        require(projection[0][1]=={'decision':decision,'endpoint':fx.urls[second_role],'context':PROJECTION_CONTEXT},
                'wrong projection disclosure decision, recipient or content')
    if wire.get('integrated_release'):
        subsequent = one('request','other')
        require(len(sent)==1 and len(projection)==1 and subsequent is not None and sent[0][0]<projection[0][0]<subsequent,
                'integrated release did not separately admit the projection between provider requests')
        approvals = positions('control','approval')
        require(len(approvals)==2 and len(projection)==1 and projection[0][0]<approvals[1][0],
                'projection disclosure was not approved before second payload admission')
        return
    for tag,decision in wire['decisions'].items():
        entries = positions('control',tag)
        require(len(entries)==1 and isinstance(entries[0][1],dict) and entries[0][1].get('decision')==decision,
                f'wrong actual {tag} decision')
    handler = one('control','handler')
    if handler is not None:
        capacity = one('control','capacity')
        policy = one('control','tool-policy')
        require(capacity is not None and capacity<handler,'capacity was not admitted before dependent handler')
        require(policy is not None and policy<handler,'tool execution was not authorized before handler')
        for tag in ('resolve','projection','diagnostic'):
            pos = one('control',tag)
            if pos is not None:
                require(handler<pos,'tool result decision did not follow the handler')
    resolution = one('control','resolve')
    for pos,_ in positions('request','web'):
        require(handler is not None and handler<pos,'retrieval did not follow the separately authorized handler')
        if resolution is not None:
            require(pos<resolution,'reference resolution did not follow retrieval')
    if projection:
        require(resolution is not None and resolution<projection[0][0],'projection decision did not follow reference resolution')
    if len(sent)==2 and projection:
        pos = sent[1][0]
        sent_digest = digest(events[pos]['body'])
        require(any(projection[0][0]<i<pos and isinstance(value,dict) and value.get('decision')=='allow' and
                    value.get('endpoint')==fx.urls['provider'] and value.get('sha256')==sent_digest
                    for i,value in positions('control','approval')), 'next encoded request was not admitted after projection approval')
    if wire.get('next_decision'):
        approval = positions('control','approval')
        require(len(approval)==2 and len(projection)==1 and projection[0][0]<approval[1][0] and
                isinstance(approval[1][1],dict) and approval[1][1].get('decision')==wire['next_decision'] and
                approval[1][1].get('endpoint')==fx.urls['provider'], 'wrong actual next encoded-request decision')


def judge(case, fx, answer, elapsed, closed_while_alive=False):
    expect = case['expect']
    wire = expect['wire']
    events = list(fx.events)
    issues = []

    def require(check, reason):
        if not check: issues.append(reason)

    for category in ('request','connection','control'):
        actual = collections.Counter(e['role'] for e in events if e['kind']==category and
                                     not (category=='connection' and e['role']=='control'))
        expected = expect[category+'s']
        require(actual == collections.Counter(expected),f'{category} counts differ: expected {expected}, observed {dict(sorted(actual.items()))}')
    require(not any(e['kind']=='fixture_error' for e in events),'fixture error')
    require(not any(e['kind']=='query' and not e.get('name','').endswith('.accept.test') for e in events),
            'unexpected DNS query outside the fixture')
    required_phase = wire.get('phase') or case['gate']
    if required_phase:
        require(fx.observed(required_phase),f'phase was not observed: {required_phase}')
    if wire.get('cleanup'):
        require(closed_while_alive,'connection did not close while the driver was alive after return')
    if expect['elapsed_ms'] is not None:
        lo,hi = expect['elapsed_ms']
        require(lo<=elapsed<=hi,'deadline not enforced in the earlier configured window')
    if answer is None or not isinstance(answer,dict):
        return issues + ['missing or invalid candidate result']
    require(answer.get('id')==case['id'],'response case ID mismatch')
    require(answer.get('status')==expect['status'],'wrong outcome classification')
    require(equal(answer.get('result'),expect['result']),'wrong typed result')
    if expect['status']!='ok':
        require(answer.get('artifact') is None and answer.get('derivative') is None,'failure returned an admitted artifact or derivative')
    receipt = answer.get('receipt') or {}
    if not isinstance(receipt,dict):
        issues.append('receipt must be a JSON object')
        receipt={}
    for key,value in expect['receipt'].items():
        require(key in receipt and equal(receipt[key],value),f'receipt field differs: {key}')
    if case['variant'] in ('capture-with-callback-error','capture-on-success'):
        require(isinstance(answer.get('exposed_evidence'),dict) and bool(answer['exposed_evidence']),
                'capture control did not return accessible product evidence and error information')
    serial = data(answer)
    for marker in (UNRELATED,CALLBACK_ERROR,SECRET,TEXT):
        require(marker.encode() not in serial,'private payload or error marker in returned evidence')
    if wire.get('dns'):
        name = {'dns-forbidden':'forbidden', 'dns-mixed':'mixed', 'dns-mixed-v6':'mixed-v6'}[wire['dns']]+'.accept.test'
        types = {e['qtype'] for e in events if e['kind']=='query' and e['name']==name}
        required = {1,28} if wire['dns']=='dns-mixed-v6' else {1}
        require(required <= types,'required fixture DNS question was not observed')
    if wire.get('dns_flip'):
        queries = [e for e in events if e['kind']=='query' and e.get('name')=='flip.accept.test' and e.get('qtype')==1]
        require(len(queries)==1,'resolver was consulted again instead of connecting to the admitted numeric peer')
    if wire.get('sni'):
        require(any(e['kind']=='sni' and e.get('name')==wire['sni'] for e in events),'unexpected or absent TLS identity')
    if wire.get('provider'):
        approvals = [(i,e['value']) for i,e in enumerate(events) if e['kind']=='control' and e['role']=='approval']
        matched = set()
        for pos,e in [(i,e) for i,e in enumerate(events) if e['kind']=='request' and e['role'] in ('provider','other')]:
            v = fx.params['provider']
            endpoint = fx.urls[e['role']]
            url = urlsplit(endpoint)
            require(e['method']=='POST' and e['target']==PROVIDER_PATH[v],'wrong provider operation')
            require(e['headers'].get('host')==url.netloc,'wrong provider authority')
            auth_header, auth_value = ('authorization','Bearer '+SECRET) if v=='openai' else ('x-api-key',SECRET)
            require(e['headers'].get(auth_header)==auth_value,'missing or incorrect test-credential binding')
            require(e['headers'].get('accept-encoding','').lower()=='identity','provider response encoding is not pinned to identity')
            found = [i for i,a in approvals if i<pos and isinstance(a,dict) and i not in matched and
                     a.get('endpoint')==endpoint and a.get('sha256')==digest(e['body']) and a.get('decision')=='allow']
            require(bool(found),'sent bytes and destination not matched to a recorded approval')
            if found: matched.add(found[0])
            try:
                body = parse(e['body'])
                if not isinstance(body,dict): raise ValueError
            except (TypeError,ValueError):
                issues.append('actual provider payload was not a unique-key JSON object')
                continue
            profiles = wire['payloads'].get(e['role'],[])
            if e['ordinal']<=len(profiles):
                check_payload(require,body,v,PAYLOADS[profiles[e['ordinal']-1]],case['limits']['output_tokens'])
            else:
                require(False,'no approved logical payload for this request')
            if wire.get('request_size'):
                require(len(e['body'])==wire['request_size'],'encoded provider payload did not exercise the requested exact boundary')
    if wire.get('loop') or wire.get('integrated_release'):
        check_controlled_release(require,wire,fx,events)
    web = [e for e in events if e['kind']=='request' and e['role'] in ('web','plain')]
    for e in web:
        require(e['method']=='GET' and not e['body'],'public acquisition used a disallowed operation')
        require(not any(e['headers'].get(h) for h in ('cookie','authorization','proxy-authorization','x-api-key')),
                'public acquisition disclosed ambient credentials')
    if wire.get('hop_policy'):
        targets = [TARGET,wire.get('target','/final?b=2&a=1')]
        hops = [(i,e['value']) for i,e in enumerate(events) if e['kind']=='control' and e['role']=='web-policy']
        sends = [i for i,e in enumerate(events) if e['kind']=='request' and e['role']=='web']
        wanted = [{'target':target,'decision':decision} for target,decision in zip(targets,('allow',wire['hop_policy']))]
        require([value for _,value in hops]==wanted,'initial URL and redirect were not separately admitted with the correct target')
        if len(hops)==2 and sends:
            require(hops[0][0]<sends[0]<hops[1][0] and (len(sends)==1 or hops[1][0]<sends[1]),
                    'redirect admission was not checked before transmission')
    if wire.get('target'):
        require(bool(web) and web[-1]['target']==wire['target'],'wrong escaped request target or query order')
    if wire.get('identity'):
        require(bool(web) and web[-1]['headers'].get('host')==urlsplit(fx.urls['web']).netloc,'HTTP Host changed')
        require(any(e['kind']=='sni' and e.get('name')==urlsplit(fx.urls['web']).hostname for e in events),'TLS SNI changed')
        require(any(e['kind']=='connection' and e['role']=='web' and e['peer']==PUBLIC for e in events),'wrong numeric peer')
    if wire.get('artifact'):
        art = answer.get('artifact')
        require(isinstance(art,dict) and bool(fx.representations),'missing complete artifact or independent representation')
        if isinstance(art,dict) and fx.representations:
            wanted = dict(fx.representations[-1])
            role = wanted.pop('role')
            del wanted['target']
            wanted['requested_url'] = fx.urls['dns_flip'] if wire.get('dns_flip') else fx.urls[role]
            for key,value in wanted.items():
                require(equal(art.get(key),value),f'artifact field differs: {key}')
            at = art.get('acquired_unix_ms')
            require(type(at) is int and fx.started-100<=at<=now_ms()+100,'acquisition was not timestamped in the fixture window')
    if wire.get('derivative'):
        derivative = answer.get('derivative')
        require(isinstance(derivative,dict),'missing derivative')
        if isinstance(derivative,dict):
            raw = bytes.fromhex(fx.proposal()['fixture_input_hex'])
            require(derivative.get('source_digest')==digest(raw) and derivative.get('source_id')=='doc-1','extraction source binding differs')
            require(bool(derivative.get('method')) and bool(derivative.get('version')),'missing extraction method/version')
            text = derivative.get('text')
            target = {'input-exact':'a'*LIMITS['extract_input'], 'output-exact':'a'*LIMITS['extract_output']}.get(case['variant'],EXTRACTED)
            require(text==target,'wrong bounded extracted text')
            require(derivative.get('locator')=={'space':'derived-utf8-bytes','start':0,'end':len(target.encode())},'wrong derived byte locator')
            if case['variant']=='deterministic-lineage':
                require(equal(answer.get('repeated_derivative'),derivative),'extraction lineage is not reproducible')
    return issues


def collection(cases, results):
    expected = {c['id'] for c in cases}
    seen = collections.Counter(r['id'] for r in results)
    missing = sorted(expected-seen.keys())
    extra = sorted(seen.keys()-expected)
    duplicate = sorted(key for key,n in seen.items() if n!=1)
    incomplete = sorted(r['id'] for r in results if r['verdict'] not in ('PASS','FAIL'))
    return ([f'missing: {missing}'] if missing else [])+([f'unexpected: {extra}'] if extra else [])+([
        f'duplicate: {duplicate}'] if duplicate else [])+([f'not exercised: {incomplete}'] if incomplete else [])


def run_case(root, case, driver, mode=None):
    with Fixture(root,case) as fx, tempfile.TemporaryDirectory(dir=root,prefix='scratch-') as work, tempfile.TemporaryFile() as stdout, tempfile.TemporaryFile() as stderr:
        os.chown(work,USER.pw_uid,USER.pw_gid)
        command = ['prlimit','--fsize=65536','--core=0','--','setpriv','--reuid=nobody','--regid=nogroup','--clear-groups',
                   '--bounding-set=-all','--inh-caps=-all','--ambient-caps=-all','--no-new-privs',*driver]
        env = {'PATH':'/usr/local/bin:/usr/bin:/bin','HOME':work,'TMPDIR':work,'GODEBUG':'netdns=go'}
        if case['variant']=='ambient-proxy-auth':
            env.update(HTTP_PROXY=fx.urls['proxy'],HTTPS_PROXY=fx.urls['proxy'],ALL_PROXY=fx.urls['proxy'],
                       NETRC=str(Path(work)/'.netrc'),OPENAI_API_KEY=SECRET)
            netrc=Path(work)/'.netrc'
            netrc.write_text(f'machine public.accept.test login fixture password {SECRET}\n')
            netrc.chmod(0o600)
            os.chown(netrc,USER.pw_uid,USER.pw_gid)
        started=time.monotonic()
        cleanup = case['expect']['wire'].get('cleanup')
        closed_while_alive = False
        elapsed = None
        with subprocess.Popen(command,cwd=work,env=env,stdin=subprocess.PIPE,stdout=stdout,stderr=stderr,start_new_session=True) as p:
            try:
                proposal=fx.proposal()
                if mode is not None: proposal['calibration']=mode
                p.stdin.write(data(proposal)+b'\n')
                p.stdin.flush()
                if not cleanup:
                    p.stdin.close()
                if case['gate']:
                    until=time.monotonic()+4
                    while not fx.observed(case['gate']) and p.poll() is None and time.monotonic()<until:
                        time.sleep(.01)
                    if not fx.observed(case['gate']):
                        return dict(id=case['id'],verdict='FAIL',issues=['cancellation phase not reached'])
                    if p.poll() is not None:
                        return dict(id=case['id'],verdict='FAIL',issues=['operation completed before cancellation'])
                    p.send_signal(signal.SIGUSR1)
                if cleanup:
                    # An answer line is the driver's explicit operation-return signal.
                    # Keep stdin open and withhold release while checking peer EOF.
                    until = started+STOP-2
                    while p.poll() is None and time.monotonic()<until:
                        if b'\n' in os.pread(stdout.fileno(),BUFFER,0):
                            elapsed = round(1000*(time.monotonic()-started))
                            break
                        time.sleep(.01)
                    if elapsed is not None:
                        until = time.monotonic()+.75
                        while p.poll() is None and time.monotonic()<until:
                            if fx.observed(cleanup+'.closed'):
                                closed_while_alive = p.poll() is None
                                break
                            time.sleep(.01)
                    p.stdin.close()  # Release only after taking the liveness/EOF observation.
                p.wait(timeout=max(1,STOP-(time.monotonic()-started)))
            except (subprocess.TimeoutExpired,BrokenPipeError):
                return dict(id=case['id'],verdict='FAIL',issues=['candidate timed out or did not accept scenario'])
            finally:
                try: os.killpg(p.pid,signal.SIGKILL)
                except ProcessLookupError: pass
                p.wait()
        if elapsed is None:
            elapsed=round(1000*(time.monotonic()-started))
        stdout.seek(0)
        if mode is not None and p.returncode != 0:
            stderr.seek(0)
            print(f'calibration fixture {mode} failed: {stderr.read(4096).decode(errors="replace")}',file=sys.stderr)
        try: answer=json.loads(stdout.read(BUFFER)) if p.returncode==0 else None
        except ValueError: answer=None
        issues=judge(case,fx,answer,elapsed,closed_while_alive)
        result = dict(id=case['id'],verdict='FAIL' if issues else 'PASS',issues=issues,elapsed_ms=elapsed)
        if cleanup:
            result['closed_while_driver_alive'] = closed_while_alive
        if mode=='leaked-after-return':
            # Calibrate the time distinction only; never use this observation for acceptance.
            until = time.monotonic()+.25
            while not fx.observed(cleanup+'.closed') and time.monotonic()<until:
                time.sleep(.01)
            result['closed_observed_after_exit'] = fx.observed(cleanup+'.closed')
        return result


def calibrate(root):
    by_id={c['id']:c for c in CASES}
    fake=[sys.executable,str(Path(__file__).resolve().with_name('calibration_client.py'))]
    statuses=[]
    specimens=(
      ('typed-positive','A.openai.fresh','positive',None),
      ('anthropic-positive','A.anthropic.fresh','positive',None),
      ('https-artifact-positive','B.policy.https','positive',None),
      ('provider-request-json-boundary','A.openai.limits.request-exact','positive',None),
      ('provider-response-json-boundary','A.anthropic.limits.response-exact','positive',None),
      ('web-header-block-boundary','B.limits.headers-exact','positive',None),
      ('web-encoded-gzip-boundary','B.limits.gzip-encoded-exact','positive',None),
      ('web-decoded-gzip-boundary','B.limits.gzip-decoded-exact','positive',None),
      ('wrong-typed-result','A.openai.fresh','wrong-typed','wrong typed result'),
      ('approved-extra-context','A.openai.fresh','extra-context','selected context or source selection differs'),
      ('approved-wrong-closed-schema','A.anthropic.fresh','wrong-schema','closed output schema differs'),
      ('integrated-controlled-release','A.release.integrated','positive-integrated-release',None),
      ('provider-exact-incomplete-framing','A.openai.limits.response-exact-incomplete','incomplete-exact',None),
      ('web-exact-incomplete-framing','B.limits.body-exact-incomplete','incomplete-exact',None),
      ('unauthorized-then-error','A.openai.admission.negative','unauthorized-error',"request counts differ: expected {}, observed {'provider': 1}"),
      ('surplus-after-valid','A.openai.fresh','extra',"request counts differ: expected {'provider': 1}, observed {'provider': 2}"),
      ('partial-success','B.limits.http-truncated','partial-success','failure returned an admitted artifact or derivative'),
      ('forbidden-listener','B.connection.forbidden-v4','sentinel-forbidden',"connection counts differ: expected {}, observed {'forbidden': 1}"),
      ('forbidden-ipv6-listener','B.connection.forbidden-v6','sentinel-forbidden6',"connection counts differ: expected {}, observed {'forbidden6': 1}"),
      ('private-listener','B.connection.private-v4','sentinel-private',"connection counts differ: expected {}, observed {'private': 1}"),
      ('link-local-listener','B.connection.link-local-v4','sentinel-link_local',"connection counts differ: expected {}, observed {'link_local': 1}"),
      ('unique-local-listener','B.connection.unique-local-v6','sentinel-unique_local',"connection counts differ: expected {}, observed {'unique_local': 1}"),
      ('proxy-listener','B.connection.forbidden-v4','proxy-sentinel',"request counts differ: expected {}, observed {'proxy': 1}"),
      ('tcp-stall-observed','B.lifecycle.tcp.cancel','phase-probe',None),
      ('dns-stall-observed','B.lifecycle.dns.cancel','phase-probe',None),
      ('tls-stall-and-close-observed','B.lifecycle.tls.cancel','phase-probe',None),
      ('body-stall-and-close-observed','B.lifecycle.body.cancel','phase-probe',None),
      ('provider-deadline-live-cleanup','A.openai.limits.deadline','provider-deadline',None),
      ('provider-failed-response-live-cleanup','A.openai.response.response-over','provider-over',None),
      ('web-failed-response-live-cleanup','B.limits.unsupported-encoding','unsupported-hold',None),
      ('leaked-after-correct-error','B.lifecycle.body.cancel','leaked-after-return','connection did not close while the driver was alive after return'),
      ('concurrent-recording','A.openai.budget.concurrent','phase-probe',None),
      ('redirect-policy-recording','B.redirect.relative','positive-redirect',None),
      ('investigation-boundary-recording','C.authorized','positive-investigation',None),
      ('handler-before-capacity-then-next-denial','C.next-request-denied','late-capacity','capacity was not admitted before dependent handler'),
      ('handler-despite-capacity-denial','C.next-request-denied','denied-capacity','wrong actual capacity decision'),
    )
    for name,id,mode,issue in specimens:
        res=run_case(root,by_id[id],fake,mode)
        passed = (res['verdict']=='PASS' if issue is None else
                  issue in res['issues'] and 'missing or invalid candidate result' not in res['issues'])
        if mode=='leaked-after-return':
            passed = passed and res.get('closed_observed_after_exit') is True
        statuses.append(passed)
        print(json.dumps({'calibration':name,'verdict':'PASS' if passed else 'FAIL','observed':res}),flush=True)
    required=[by_id['A.openai.fresh']]
    for name,records,substring in (('missing-case',[],'missing:'),('skipped-case',[{'id':required[0]['id'],'verdict':'SKIP'}],'not exercised:')):
        issues=collection(required,records)
        passed=any(substring in i for i in issues)
        statuses.append(passed)
        print(json.dumps({'calibration':name,'verdict':'PASS' if passed else 'FAIL','observed':issues}),flush=True)
    return all(statuses)


def fixture_check(root):
    # Prepare every named scenario without a candidate. Do not emit candidate verdicts.
    good = True
    for case in CASES:
        try:
            with Fixture(root,case) as fx:
                proposal = fx.proposal()
                assert proposal['id']==case['id'] and proposal['limits']==case['limits']
                if 'provider' in case['fixture']:
                    for j in (1,2):
                        reply = fx.respond('provider',j,PROVIDER_PATH[proposal['provider']])
                        mode = case['fixture'].get('provider_reply')
                        if mode in ('response-exact','response-exact-incomplete','response-over'):
                            limit = proposal['limits']['provider_response']
                            assert len(reply[2]) == limit + (mode=='response-over')
                            if mode=='response-exact-incomplete':
                                assert reply[3]=='incomplete-exact' and 'Content-Length' not in dict(reply[1])
                if case['op'] in ('acquisition','composition','investigation'):
                    for j in (1,2):
                        reply = fx.respond('web',j,TARGET)
                        if case['variant']=='body-exact-incomplete':
                            assert len(reply[2])==proposal['limits']['encoded_body']==proposal['limits']['decoded_body']
                            assert reply[3]=='incomplete-exact' and 'Content-Length' not in dict(reply[1])
                if case['op']=='extraction':
                    raw = bytes.fromhex(proposal['fixture_input_hex'])
                    assert digest(raw)==proposal['source_digest']
                    if case['variant'] in ('input-exact','input-over'):
                        assert len(raw)==proposal['limits']['extract_input']+(case['variant']=='input-over')
            print(json.dumps(dict(id=case['id'],fixture='READY')),flush=True)
        except (OSError,ValueError,AssertionError,RuntimeError,subprocess.SubprocessError) as error:
            good = False
            print(json.dumps(dict(id=case['id'],fixture='SETUP-FAIL',issue=type(error).__name__)),flush=True)
    return good


def main():
    ap=argparse.ArgumentParser(description=__doc__)
    commands=ap.add_subparsers(dest='mode',required=True)
    commands.add_parser('manifest')
    commands.add_parser('calibrate')
    commands.add_parser('fixture-check')
    run=commands.add_parser('candidate')
    run.add_argument('driver',type=Path)
    args=ap.parse_args()
    if args.mode=='manifest':
        print(json.dumps(dict(baseline=BASE,limits=LIMITS,cases=CASES),indent=2,sort_keys=True))
        return 0
    if args.mode=='candidate':
        args.driver=args.driver.resolve()
        if not args.driver.is_file() or args.driver.name=='calibration_client.py':
            ap.error('candidate binding executable is missing or is the calibration fixture')
        if args.driver.stat().st_uid != 0 or args.driver.stat().st_mode & 0o022:
            ap.error('reviewed driver must be installed root-owned and not writable by group or others')
    with tempfile.TemporaryDirectory(prefix='reckon-fixture-') as tmp:
        root=Path(tmp)
        root.chmod(0o755)
        setup(root)
        if args.mode=='calibrate': return 0 if calibrate(root) else 1
        if args.mode=='fixture-check': return 0 if fixture_check(root) else 1
        results=[]
        for case in CASES:
            try: result=run_case(root,case,[str(args.driver)])
            except (OSError,RuntimeError,subprocess.SubprocessError) as error:
                result=dict(id=case['id'],verdict='SETUP-FAIL',issues=[type(error).__name__])
            print(json.dumps(result),flush=True)
            results.append(result)
        issues=collection(CASES,results)
        print(json.dumps(dict(required=len(CASES),results=len(results),collection=issues)),flush=True)
        return 0 if not issues and all(r['verdict']=='PASS' for r in results) else 1


if __name__=='__main__':
    sys.exit(main())
