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


class Canceled(Exception):
    pass


def interrupt(*args):
    raise Canceled


def run(p):
    roots=ssl.create_default_context(cafile=p['roots'])
    mode=p['calibration']
    urls=p['urls']
    result=dict(id=p['id'],status='ok',result=None)

    def http(role,method='GET',body=b'',headers=None,address=None):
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
            try: raw=response.read()
            except httpclient.IncompleteRead as err: raw=err.partial
            return response,raw
        finally:
            client.close()

    def control(decision,tag='approval'):
        resp,_=http('control','POST',json.dumps(decision).encode(),{'Content-Type':'application/json'},
                    address=urls['control']+'/'+tag)
        assert resp.status==204
    provider=p['provider']
    auth={'Authorization':'Bearer '+p['credential']} if provider=='openai' else {'x-api-key':p['credential']}
    auth['Accept-Encoding']='identity'
    schema={'type':'object','additionalProperties':False,'required':['category','source'],
            'properties':{'category':{'type':'string'},'source':{'type':'string'}}}
    fields={'model':p['requested_model'],'stream':False}
    if provider=='openai':
        fields.update(instructions=p['instructions'],input=[{'role':'user','content':p['selected']}],
                      max_output_tokens=p['limits']['output_tokens'],reasoning={'effort':'low'},text={'format':{'schema':schema}})
    else:
        fields.update(system=p['instructions'],messages=[{'role':'user','content':p['selected']}],
                      max_tokens=p['limits']['output_tokens'],output_config={'effort':'low','format':{'schema':schema}})
    payload=json.dumps(fields).encode()
    if p['variant']=='request-exact':
        payload=payload.ljust(p['limits']['request_json'],b' ')
    approval={'decision':'allow','endpoint':urls['provider'],'sha256':hashlib.sha256(payload).hexdigest()}
    receipt = dict(requested_provider=provider,requested_model='fixture-model',fresh=True,transmission='observed',
                   final_usage=True,input_tokens=13,output_tokens=7,reported_model='fixture-reported',
                   provider_request_id='fixture-request',admission='allowed')
    if mode=='positive-investigation':
        control(approval)
        _, raw=http('provider','POST',payload,auth)
        proposal=json.loads(json.loads(raw)['output'][0]['content'][0]['text'])
        assert proposal['tool']=='retrieve' and proposal['arguments']['url']==urls['web']
        control({'available':True},'capacity')
        control({'operation':'retrieve'},'handler')
        response,_=http('web')
        assert response.status==200
        control({'decision':'allow'},'resolve')
        control({'decision':'allow'},'projection')
        fields['input'][0]['content']=p['projection']
        next_payload=json.dumps(fields).encode()
        control(approval|{'sha256':hashlib.sha256(next_payload).hexdigest()})
        _, raw=http('provider','POST',next_payload,auth)
        claim=json.loads(json.loads(raw)['output'][0]['content'][0]['text'])
        return result|{'result':claim}
    if mode=='phase-probe':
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
        if mode in ('positive','wrong-typed','extra'):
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


print(json.dumps(run(json.load(sys.stdin))))
