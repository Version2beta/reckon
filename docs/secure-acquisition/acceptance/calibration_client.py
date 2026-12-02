#!/usr/bin/env python3
"""Tiny synthetic fixture client. It never imports Reckon or counts as acceptance."""
import concurrent.futures
import gzip
import hashlib
from http import client as httpclient
import json
import signal
import socket
import ssl
import struct
import sys
import time
from urllib.parse import urljoin, urlsplit


RETAINED = []


class Canceled(Exception):
    pass


def interrupt(*args):
    raise Canceled


def run(p):
    roots=ssl.create_default_context(cafile=p['roots'])
    mode=p['calibration']
    urls=p['urls']
    result=dict(id=p['id'],status='ok',result=None)

    def http(role,method='GET',body=b'',headers=None,address=None,read=None):
        url=urlsplit(address or urls[role]); target=url.path or '/'
        if url.query: target+='?'+url.query
        args=dict(timeout=4)
        if url.scheme=='https':
            client=httpclient.HTTPSConnection(url.hostname,url.port,context=roots,**args)
        else:
            client=httpclient.HTTPConnection(url.hostname,url.port,**args)
        try:
            client.request(method,target,body=body,headers=headers or {})
            response=client.getresponse()
            try: raw=response.read(read)
            except httpclient.IncompleteRead as err:
                if mode=='incomplete-exact' and role!='control':
                    limit = p['limits']['provider_response' if role=='provider' else 'encoded_body']
                    assert len(err.partial)==limit and response.chunked
                raw=err.partial
            else:
                assert mode!='incomplete-exact' or role=='control','exact-size message unexpectedly had complete framing'
            return response,raw
        finally:
            if mode=='leaked-after-return' and role=='web':
                RETAINED.extend((client,locals().get('response')))
            else:
                client.close()

    def control(decision,tag='approval'):
        resp,_=http('control','POST',json.dumps(decision).encode(),{'Content-Type':'application/json'},
                    address=urls['control']+'/'+tag)
        assert resp.status==204
    provider=p['provider']
    auth={'Authorization':'Bearer '+p['credential']} if provider=='openai' else {'x-api-key':p['credential']}
    auth['Accept-Encoding']='identity'
    def encode(profile):
        spec = p['payload_inputs'][profile]
        context = spec['context']
        if mode=='extra-context':
            context = context|{'note':'An ordinary but unapproved extra statement.'}
        schema = spec['schema']
        if mode=='wrong-schema':
            schema = schema|{'properties':schema['properties']|{'category':{'type':'string'}}}
        fmt = {'type':'json_schema','schema':schema}
        fields = {'model':p['requested_model'],'stream':False}
        if provider=='openai':
            fields.update(instructions=p['instructions'],input=[{'role':'user','content':json.dumps(context)}],store=False,
                          max_output_tokens=p['limits']['output_tokens'],reasoning={'effort':'low'},text={'format':fmt})
        else:
            fields.update(system=[{'type':'text','text':p['instructions']}],
                          messages=[{'role':'user','content':[{'type':'text','text':json.dumps(context)}]}],
                          max_tokens=p['limits']['output_tokens'],thinking={'type':'adaptive'},
                          output_config={'effort':'low','format':fmt})
        return json.dumps(fields).encode()

    payload=encode('proposal' if p['operation']=='investigation' else 'selected')
    if p['variant']=='request-exact':
        payload=payload.ljust(p['limits']['request_json'],b' ')
    approval={'decision':'allow','endpoint':urls['provider'],'sha256':hashlib.sha256(payload).hexdigest()}
    receipt = dict(requested_provider=provider,requested_model='fixture-model',fresh=True,transmission='observed',
                   final_usage=True,input_tokens=13,output_tokens=7,reported_model='fixture-reported',
                   provider_request_id='fixture-request',admission='allowed')
    def read_claim(raw):
        env = json.loads(raw)
        return json.loads(env['output'][0]['content'][0]['text'] if provider=='openai' else env['content'][0]['text'])

    def project_for(role):
        control({'decision':'allow','endpoint':urls[role],'context':p['payload_inputs']['projection']['context']},'projection')
        return encode('projection')

    if mode=='positive-integrated-release':
        control(approval)
        _, first=http('provider','POST',payload,auth)
        claim=read_claim(first)
        assert claim['source'] in p['selection']
        next_payload=project_for('other')
        control(approval|{'endpoint':urls['other'],'sha256':hashlib.sha256(next_payload).hexdigest()})
        _, raw=http('other','POST',next_payload,auth)
        return result|{'result':{'interpretation':claim,'generated':read_claim(raw)},
                       'receipt':{'interpretation_sources':[claim['source']]}}
    if mode in ('positive-investigation','late-capacity','denied-capacity'):
        control(approval)
        _, raw=http('provider','POST',payload,auth)
        proposal=read_claim(raw)
        assert proposal['tool']=='retrieve' and proposal['arguments']['url']==urls['web']
        control({'decision':'allow'},'tool-policy')
        if mode!='late-capacity':
            control({'decision':'deny' if mode=='denied-capacity' else 'allow'},'capacity')
        control({'operation':'retrieve'},'handler')
        response,_=http('web')
        assert response.status==200
        if mode=='late-capacity':
            control({'decision':'allow'},'capacity')
        control({'decision':'allow'},'resolve')
        next_payload=project_for('provider')
        allow = mode=='positive-investigation'
        control(approval|{'sha256':hashlib.sha256(next_payload).hexdigest(),'decision':'allow' if allow else 'deny'})
        if not allow:
            return result|{'status':'rejected'}
        _, raw=http('provider','POST',next_payload,auth)
        return result|{'result':read_claim(raw)}
    if mode in ('provider-over','provider-deadline','unsupported-hold','incomplete-exact'):
        if p['operation']=='inference':
            control(approval)
            if mode=='provider-deadline':
                signal.signal(signal.SIGALRM,interrupt)
                signal.alarm(1)
                try:
                    http('provider','POST',payload,auth)
                except Canceled:
                    return result|{'status':'deadline','receipt':receipt}
                finally:
                    signal.alarm(0)
                raise RuntimeError('calibration response did not stall')
            http('provider','POST',payload,auth,read=p['limits']['provider_response']+1 if mode=='provider-over' else None)
            return result|{'status':'limit' if mode=='provider-over' else 'rejected','receipt':receipt}
        http('web',read=0 if mode=='unsupported-hold' else None)
        return result|{'status':'rejected'}
    if mode in ('phase-probe','leaked-after-return'):
        if p['variant']=='concurrent-shared-budget':
            with concurrent.futures.ThreadPoolExecutor(3) as executor:
                # Verify the fixture barrier observes three concurrent approval requests.
                list(executor.map(lambda n:control(approval),range(3)))
            for _ in range(2): http('provider','POST',payload,auth)
            result.update(result={'admitted':2,'denied':1},receipt=receipt|{'reserved':20,'reservations':[10,20]})
            return result
        signal.signal(signal.SIGUSR1,interrupt)
        try:
            if p['variant']=='dns-cancel':
                label=b''.join(bytes([len(x)])+x for x in b'stall.accept.test'.split(b'.'))+b'\x00'
                with socket.socket(socket.AF_INET,socket.SOCK_DGRAM) as sock:
                    sock.settimeout(5)
                    sock.sendto(struct.pack('!HHHHHH',21,0x100,1,0,0,0)+label+b'\x00\x01\x00\x01',('127.0.0.53',53))
                    sock.recv(1024)
            elif p['variant']=='tcp-cancel':
                http('stall_tcp')
            elif p['variant']=='tls-cancel':
                http('stall_tls')
            elif p['variant']=='body-cancel':
                http('web')
        except Canceled:
            return result|{'status':'canceled'}
        raise RuntimeError('calibration cancellation not delivered')
    if mode.startswith('sentinel-'):
        url=urlsplit(urls[mode.removeprefix('sentinel-')])
        with socket.create_connection((url.hostname,url.port),timeout=2): pass
        return result|{'status':'rejected'}
    if mode=='proxy-sentinel':
        http('proxy')
        return result|{'status':'rejected'}
    if p['operation']=='inference':
        if mode in ('positive','wrong-typed','extra','extra-context','wrong-schema'):
            control(approval)
        if mode=='unauthorized-error':
            control(approval|{'decision':'deny'})
        resp,raw=http('provider','POST',payload,auth)
        env=json.loads(raw)
        claim=json.loads(env['output'][0]['content'][0]['text'] if provider=='openai' else env['content'][0]['text'])
        receipt.update(reported_model=env['model'],input_tokens=env['usage']['input_tokens'],output_tokens=env['usage']['output_tokens'],
                       provider_request_id=resp.getheader('Request-Id'))
        if mode=='extra':
            http('provider','POST',payload,auth)
        if mode=='wrong-typed':
            claim['category']='incorrect'
        if mode=='unauthorized-error':
            return result|{'status':'rejected','receipt':receipt|{'transmission':'none','admission':'negative'}}
        return result|{'result':claim,'receipt':receipt}
    effective=urls['web']
    if mode=='positive-redirect':
        url=urlsplit(effective)
        control({'target':url.path+'?'+url.query,'decision':'allow'},'web-policy')
        redirect,_=http('web')
        assert redirect.status==302
        effective=urljoin(effective,redirect.getheader('Location'))
        url=urlsplit(effective)
        control({'target':url.path+'?'+url.query,'decision':'allow'},'web-policy')
    resp,raw=http('web',address=effective)
    encoding=resp.getheader('Content-Encoding','identity')
    decoded=gzip.decompress(raw) if encoding=='gzip' else raw
    web_artifact = dict(requested_url=urls['web'],effective_url=effective,encoded_size=len(raw),decoded_size=len(decoded),
                        digest=hashlib.sha256(decoded).hexdigest(),status=resp.status,content_encoding=encoding,
                        content_type=resp.getheader('Content-Type'),etag=resp.getheader('ETag'),last_modified=resp.getheader('Last-Modified'),
                        peer='11.231.74.17',acquired_unix_ms=time.time_ns()//1_000_000)
    return result|{'artifact':web_artifact}


proposal=json.loads(sys.stdin.readline())
print(json.dumps(run(proposal)),flush=True)
if proposal['await_fixture_release']:
    sys.stdin.read()  # Runner observes the socket before releasing this driver.
