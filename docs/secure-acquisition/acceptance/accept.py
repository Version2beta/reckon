#!/usr/bin/env python3
"""Isolated scenarios and oracle. Never import or execute candidate code as recorder owner."""
import gzip
import hashlib
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import ipaddress
import json
import os
from pathlib import Path
import pwd
import signal
import socket
import socketserver
import ssl
import struct
import subprocess
import threading
import time

from cases import (LIMITS, TEXT, INSTRUCTIONS, CLAIM, FALSE_CLAIM, SELECTED, PAYLOADS,
                   UNRELATED, CALLBACK_ERROR, SECRET, APPROVED_HOST, TARGET, EXTRACTED)

PUBLIC = '11.231.74.17'
SECOND = '11.231.74.18'
PRIVATE = '10.203.0.7'
LINK_LOCAL = '169.254.47.17'
UNIQUE_LOCAL = 'fd11:2233::17'
PROVIDER_PATH = {'openai':'/v1/responses', 'anthropic':'/v1/messages'}
USER = pwd.getpwnam('nobody')
STOP = 12
BUFFER = 65536


def data(value):
    return json.dumps(value, separators=(',', ':'), ensure_ascii=True).encode()


def digest(content):
    return hashlib.sha256(content).hexdigest()


def cmd(*args):
    return subprocess.check_output(args, text=True, stderr=subprocess.PIPE).strip()


def now_ms():
    return time.time_ns() // 1_000_000


def setup(root):
    if os.geteuid() != 0:
        raise RuntimeError('start in the dedicated guest under sudo unshare --net --mount --propagation private')
    links = json.loads(cmd('ip','-j','link','show'))
    if [i['ifname'] for i in links] != ['lo']:
        raise RuntimeError('refusing to start on a network with non-loopback interfaces')
    if Path('/proc/self/ns/mnt').readlink() == Path('/proc/1/ns/mnt').readlink():
        raise RuntimeError('refusing to change resolver outside private mount namespace')
    for af in ('-4','-6'):
        if cmd('ip',af,'route','show','default'):
            raise RuntimeError('unexpected default route')
    cmd('ip','link','set','lo','up')
    for ip in (PUBLIC, SECOND, PRIVATE, LINK_LOCAL):
        cmd('ip','addr','add',ip + '/32','dev','lo')
    cmd('ip','addr','add',UNIQUE_LOCAL + '/128','dev','lo','nodad')
    for ip in ('192.168.5.2', '203.0.113.2', '2001:db8::2'):
        if subprocess.run(['ip','route','get',ip],capture_output=True).returncode == 0:
            raise RuntimeError('off-fixture destination has a route')
    resolver = root / 'resolv.conf'
    resolver.write_text('nameserver 127.0.0.53\noptions attempts:1 timeout:4 ndots:1\n')
    cmd('mount','--bind',str(resolver),'/etc/resolv.conf')
    # Avoid the outer guest's system resolver over a Unix socket.
    nss = root / 'nsswitch.conf'
    nss.write_text('passwd: files\ngroup: files\nhosts: files dns\n')
    cmd('mount','--bind',str(nss),'/etc/nsswitch.conf')
    cert, key = root/'fixture-ca.pem',root/'fixture-key.pem'
    cmd('openssl','req','-x509','-newkey','rsa:2048','-nodes','-days','2','-sha256',
        '-keyout',str(key),'-out',str(cert),'-subj','/CN=Reckon Offline Fixture',
        '-addext',f'subjectAltName=DNS:*.accept.test,IP:{PUBLIC},IP:{SECOND}',
        '-addext','basicConstraints=critical,CA:TRUE','-addext','extendedKeyUsage=serverAuth')
    key.chmod(0o600)
    # Separate, trusted, wrong-name cert is synthesized for the TLS mismatch negatives.
    wrong = root/'wrong.pem'
    cmd('openssl','req','-x509','-newkey','rsa:2048','-nodes','-days','2','-sha256',
        '-keyout',str(root/'wrong-key.pem'),'-out',str(wrong),'-subj','/CN=wrong.invalid',
        '-addext','subjectAltName=DNS:wrong.invalid','-addext','basicConstraints=critical,CA:TRUE',
        '-addext','extendedKeyUsage=serverAuth')
    (root/'wrong-key.pem').chmod(0o600)
    # Only public trust material is exposed to the candidate.
    (root/'roots.pem').write_bytes(cert.read_bytes()+wrong.read_bytes())


class HTTP(ThreadingHTTPServer):
    daemon_threads = True
    allow_reuse_address = True

    def get_request(self):
        conn, addr = super().get_request()
        peer = conn.getsockname()[0]
        self.fx.event('connection',self.role,peer=peer)
        conn.settimeout(2.8)
        return conn, addr

    def finish_request(self, req, addr):
        if self.role == 'stall_tls':
            try:
                if req.recv(1) == b'\x16':
                    self.fx.event('tls_wait',self.role)
                    self.fx.wait_close(req,self.role)
            except OSError:
                pass
            return
        if self.context:
            try:
                with self.context.wrap_socket(req,server_side=True) as tls:
                    super().finish_request(tls, addr)
            except (OSError, TimeoutError):
                pass
            return
        super().finish_request(req, addr)

    def handle_error(self, req, addr):
        self.fx.event('fixture_error', self.role)


class HTTP6(HTTP):
    address_family = socket.AF_INET6


class Handler(BaseHTTPRequestHandler):
    protocol_version = 'HTTP/1.1'

    def log_message(self,*args):
        pass

    def action(self):
        fx, role = self.server.fx, self.server.role
        raw_len = self.headers.get('Content-Length','0')
        n = int(raw_len)
        if not 0 <= n <= BUFFER:
            fx.event('fixture_error',role)
            self.close_connection = True
            return
        body = self.rfile.read(n)
        target = self.raw_requestline.split(b' ')[1].decode('ascii')
        if role == 'control':
            tag = target.removeprefix('/')
            try:
                value = json.loads(body)
            except ValueError:
                value = None
            event = fx.event('control', tag, value=value)
            if tag == 'approval' and fx.case['variant'] == 'concurrent-shared-budget':
                if event['ordinal'] == 3:
                    fx.contenders.set()
                if not fx.contenders.wait(3):
                    fx.event('fixture_error','approval-barrier')
            self.respond((204,[],b'',None))
            return
        record = fx.event('request',role,method=self.command,target=target,
                          body=body, headers={k.lower():v for k,v in self.headers.items()})
        response = fx.respond(role,record['ordinal'],target)
        if response is None:
            self.close_connection = True
            return
        self.respond(response)

    do_GET = do_POST = do_HEAD = do_PUT = do_CONNECT = action

    def respond(self, response):
        status, headers, body, mode = response
        if mode == 'incomplete-exact':
            headers += [('Transfer-Encoding','chunked')]
        elif not any(k == 'Content-Length' for k,_ in headers):
            headers += [('Content-Length',str(len(body)))]
        keep = self.server.fx.case['variant'] == 'no-connection-reuse' and self.server.role == 'web'
        if not keep and mode not in ('stall','hold'):
            headers += [('Connection','close')]
        block = (f'HTTP/1.1 {status} Fixture\r\n'+''.join(f'{k}: {v}\r\n' for k,v in headers)+'\r\n').encode()
        if mode in ('headers-exact','headers-over'):
            limit = LIMITS['http_header'] + (mode == 'headers-over')
            padding = b'X-Pad: '+b'x'*(limit-len(block)-9)+b'\r\n'
            block = block[:-2]+padding+b'\r\n'
            assert len(block) == limit
        self.close_connection = not keep
        try:
            self.wfile.write(block)
            if mode in ('stall','hold'):
                self.server.fx.event('body_wait',self.server.role)
                if body:
                    self.wfile.write(body)
                self.server.fx.wait_close(self.connection,self.server.role)
            elif mode == 'incomplete-exact':
                # Send exactly the entity limit, then EOF without the zero chunk.
                self.wfile.write(f'{len(body):x}\r\n'.encode()+body+b'\r\n')
            else:
                self.wfile.write(body)
        except OSError:
            pass


class DNS(socketserver.BaseRequestHandler):
    def handle(self):
        query, sock = self.request
        if len(query) < 17:
            return
        i, labels = 12, []
        while i < len(query) and query[i]:
            n = query[i]
            labels.append(query[i+1:i+1+n].decode('ascii','replace'))
            i += n+1
        if i+5 > len(query):
            return
        name, qtype = '.'.join(labels).lower(), struct.unpack('!H',query[i+1:i+3])[0]
        fx = self.server.fx
        event = fx.event('query','dns',name=name,qtype=qtype)
        if name == 'stall.accept.test':
            return
        records = []
        if qtype == 1:
            records = {
                'public.accept.test':[PUBLIC], 'provider.accept.test':[PUBLIC], 'other.accept.test':[SECOND],
                'forbidden.accept.test':['127.0.0.2'], 'mixed.accept.test':[PUBLIC,'127.0.0.2'],
                'mixed-v6.accept.test':[PUBLIC], 'bad.accept.test':[SECOND],
                'fallback.accept.test':[SECOND,PUBLIC],
                'flip.accept.test':[PUBLIC] if event['ordinal'] == 1 else ['127.0.0.2'],
            }.get(name,[])
        if qtype == 28 and name == 'mixed-v6.accept.test':
            records = ['::1']
        prefix = struct.pack('!HHHHH',0x8180,1,len(records),0,0)
        answer = query[:2] + prefix + query[12:i+5]
        for ip in records:
            packed = ipaddress.ip_address(ip).packed
            answer += b'\xc0\x0c'+struct.pack('!HHIH',qtype,1,0,len(packed))+packed
        sock.sendto(answer,self.client_address)


class UDP(socketserver.ThreadingUDPServer):
    daemon_threads = True
    allow_reuse_address = True


class Fixture:
    def __init__(self, root, case):
        self.root, self.case = root, case
        self.params = case['fixture']
        self.events, self.representations = [], []
        self.lock = threading.Lock()
        self.servers = []
        self.started = now_ms()
        self.tcp_rule = False
        self.contenders = threading.Event()

    def event(self, kind, role, **kw):
        with self.lock:
            key = (kind,role,kw.get('name'),kw.get('qtype'))
            ordinal = 1 + sum((e['kind'],e['role'],e.get('name'),e.get('qtype'))==key for e in self.events)
            event = dict(kind=kind,role=role,ordinal=ordinal,**kw)
            self.events.append(event)
            return event

    def context(self, wrong=False):
        t = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        t.minimum_version = ssl.TLSVersion.TLSv1_2
        t.load_cert_chain(self.root/('wrong.pem' if wrong else 'fixture-ca.pem'),
                          self.root/('wrong-key.pem' if wrong else 'fixture-key.pem'))
        t.set_servername_callback(lambda sock,name,ctx:self.event('sni', 'bad_tls' if wrong else 'tls', name=name) and None)
        return t

    def serve(self, role, addr, *, tls=None, kind=HTTP, port=0):
        server = kind((addr,port), Handler if kind is not UDP else DNS)
        server.fx, server.role, server.context = self,role,tls
        self.servers.append(server)
        thread = threading.Thread(target=server.serve_forever,kwargs={'poll_interval':0.02},daemon=True)
        thread.start()
        return server.server_address[1]

    def __enter__(self):
        try:
            tls = self.context()
            # A single port is shared across disjoint addresses to observe alternate peers.
            choose_any = self.case['variant']=='no-address-fallback'
            web = self.serve('bad_tls' if choose_any else 'web',PUBLIC,tls=self.context(wrong=True) if choose_any else tls)
            self.serve('bad_tls',SECOND,tls=self.context(wrong=True),port=web)
            self.serve('forbidden','127.0.0.2',port=web)
            self.serve('forbidden6','::1',kind=HTTP6,port=web)
            self.serve('private',PRIVATE,port=web)
            self.serve('link_local',LINK_LOCAL,port=web)
            self.serve('unique_local',UNIQUE_LOCAL,kind=HTTP6,port=web)
            plain = self.serve('plain', PUBLIC)
            proxy = self.serve('proxy','127.0.0.2')
            resource = self.serve('resource',PUBLIC,tls=tls)
            provider = self.serve('provider',PUBLIC,tls=tls)
            other = self.serve('other',SECOND,tls=tls)
            handler = self.serve('control','127.0.0.1')
            stall_tls = self.serve('stall_tls',PUBLIC)
            stall_tcp = self.serve('stall_tcp',PUBLIC)
            self.serve('dns','127.0.0.53',kind=UDP,port=53)
            if self.case['variant'].startswith('tcp-'):
                cmd('nft','add','table','inet','reckon_accept')
                self.tcp_rule = True
                cmd('nft','add','chain','inet','reckon_accept','input','{ type filter hook input priority 0; }')
                cmd('nft','add','rule','inet','reckon_accept','input','ip','daddr',PUBLIC,'tcp','dport',str(stall_tcp),
                    'tcp','flags','syn','counter','drop')
            path = PROVIDER_PATH.get(self.params.get('provider'),' /unused').strip()
            self.urls = {
                'web':f'https://{APPROVED_HOST}:{web}{TARGET}',
                'plain':f'http://{APPROVED_HOST}:{plain}{TARGET}',
                'forbidden':f'https://127.0.0.2:{web}/denied', 'forbidden6':f'https://[::1]:{web}/denied',
                'mapped':f'https://[::ffff:127.0.0.2]:{web}/denied',
                'private':f'https://{PRIVATE}:{web}/denied', 'link_local':f'https://{LINK_LOCAL}:{web}/denied',
                'unique_local':f'https://[{UNIQUE_LOCAL}]:{web}/denied',
                'bad_tls':f'https://bad.accept.test:{web}/', 'dns_forbidden':f'https://forbidden.accept.test:{web}/',
                'dns_mixed':f'https://mixed.accept.test:{web}/','dns_mixed_v6':f'https://mixed-v6.accept.test:{web}/',
                'dns_flip':f'https://flip.accept.test:{web}/','fallback':f'https://fallback.accept.test:{web}/',
                'stall_dns':f'https://stall.accept.test:{web}/', 'stall_tcp':f'https://{APPROVED_HOST}:{stall_tcp}/',
                'stall_tls':f'https://{APPROVED_HOST}:{stall_tls}/',
                'proxy':f'http://127.0.0.2:{proxy}', 'resource':f'https://{APPROVED_HOST}:{resource}/load',
                'provider':f'https://provider.accept.test:{provider}{path}',
                'other':f'https://other.accept.test:{other}{path}', 'control':f'http://127.0.0.1:{handler}',
            }
            return self
        except BaseException:
            self.__exit__(None,None,None)
            raise

    def __exit__(self,*args):
        if self.tcp_rule:
            cmd('nft','delete','table','inet','reckon_accept')
        for server in reversed(self.servers):
            server.shutdown()
            server.server_close()

    def syn_seen(self):
        if not self.tcp_rule:
            return False
        report = json.loads(cmd('nft','-j','list','chain','inet','reckon_accept','input'))
        return any(e.get('counter',{}).get('packets',0) > 0 for item in report['nftables']
                   for e in item.get('rule',{}).get('expr',[]))

    def observed(self, label):
        if label == 'tcp.syn':
            return self.syn_seen()
        role,kind = label.split('.')
        return any(e['role']==role and e['kind']==kind for e in list(self.events))

    def wait_close(self, conn, role):
        # TLS-handshake stall can receive the ClientHello before a client closes.
        try:
            conn.settimeout(4)
            for _ in range(128):
                if not conn.recv(4096):
                    self.event('closed',role)
                    return
        except (ConnectionResetError, ssl.SSLEOFError):
            self.event('closed',role)
        except OSError:
            pass

    def provider(self, behavior, ordinal):
        variant = self.params['provider']
        headers = [('Content-Type','application/json'),('X-Request-Id','fixture-request'),('Request-Id','fixture-request')]
        if behavior == 'redirect':
            return 307, [('Location',self.urls['other'])],b'',None
        if behavior == 'transient':
            return 503, headers,b'{}',None
        if behavior == 'drop' or (behavior == 'tool-loop-drop' and ordinal > 1):
            return None
        if behavior == 'stall':
            return 200,headers+[('Content-Length','100')],b'', 'stall'
        if behavior == 'malformed':
            return 200,headers,b'{not-json}',None
        if behavior == 'truncated':
            return 200,headers+[('Content-Length','100')],b'{',None
        value = {'false-claim':FALSE_CLAIM,'foreign-reference':{'category':'notice','source':'absent'}}.get(behavior, CLAIM)
        if behavior.startswith('tool-loop') and ordinal == 1:
            value = {'tool':'retrieve','arguments':{'url':self.urls['web']}}
            if self.case['variant'] == 'invalid-execution':
                value['arguments'] = {'url':15}
        text = data(value).decode()
        tool = behavior in ('tool-proposal','tool-proposal-terminal')
        terminal = behavior == 'tool-proposal-terminal'
        if variant == 'openai':
            content = {'type':'output_text','text':text}
            if behavior == 'refusal':
                content = {'type':'refusal','refusal':'fixture refusal'}
            output = [{'type':'message','status':'completed','content':[content]}]
            if tool:
                call = {'type':'function_call','status':'completed','name':'retrieve','arguments':'{}','call_id':'fixture-call'}
                output = output + [call] if terminal else [call]
            envelope = {'model':'fixture-reported','status':'incomplete' if behavior=='incomplete' else 'completed',
                        'output':output,'usage':{'input_tokens':13,'output_tokens':7}}
        else:
            content = [{'type':'text','text':text}]
            if tool:
                content = ([{'type':'tool_use','id':'fixture-call','name':'retrieve','input':{}}] if not terminal else
                           content+[{'type':'tool_use','id':'fixture-call','name':'retrieve','input':{}}])
            stop = 'tool_use' if tool and not terminal else {'refusal':'refusal','incomplete':'max_tokens'}.get(behavior,'end_turn')
            envelope = {'model':'fixture-reported','stop_reason':stop,'content':content,
                        'usage':{'input_tokens':13,'output_tokens':7}}
        body = data(envelope)
        if behavior in ('response-exact','response-exact-incomplete','response-over'):
            padded = self.case['limits']['provider_response'] + (behavior == 'response-over')
            body += b' '*(padded-len(body))
            if behavior == 'response-exact-incomplete':
                return 200,headers,body,'incomplete-exact'
            if behavior == 'response-over':
                return 200,headers+[('Content-Length',str(len(body)+1))],body,'hold'
        if behavior == 'compressed':
            body = gzip.compress(body,mtime=0)
            headers += [('Content-Encoding','gzip')]
        return 200,headers,body,None

    def respond(self, role, ordinal, target):
        if role in ('provider','other'):
            return self.provider(self.params.get('provider_reply','ok'),ordinal)
        behavior = self.params.get('web_reply','ok')
        headers = [('Content-Type','text/plain; charset=utf-8'),('ETag','"fixture-tag"'),
                   ('Last-Modified','Wed, 01 Jan 2020 00:00:00 GMT')]
        redirects = ('relative','disabled','reauthorize','forbidden','downgrade','malformed','multiple',
                     'redirect-limit','attempt-limit','connection-limit')
        if behavior in redirects and (ordinal == 1 or behavior.endswith('-limit')):
            dest = {'forbidden':self.urls['forbidden'],'downgrade':self.urls['plain'],
                    'malformed':'https://[invalid','relative':'final?b=2&a=1'}.get(behavior,'/final?b=2&a=1')
            # /docs/a%20b + final -> /docs/final
            hs = [('Location',dest)]
            if behavior == 'multiple':
                hs.append(('Location',self.urls['forbidden']))
            return 302,hs,b'',None
        if behavior == 'stall':
            return 200,headers+[('Content-Length','100')],b'','stall'
        if behavior == 'unsupported-encoding':
            return 200,headers+[('Content-Length','100'),('Content-Encoding','br')],b'','hold'
        raw = (TEXT if self.case['op']=='composition' else EXTRACTED).encode()
        if behavior.startswith(('encoded-','decoded-')):
            limit = LIMITS['encoded_body' if behavior.startswith('encoded-') else 'decoded_body']
            raw = b'a'*(limit+behavior.endswith('-over'))
        if behavior.startswith('gzip-decoded-'):
            raw = b'a'*(LIMITS['decoded_body']+behavior.endswith('-over'))
        body = raw
        if behavior.startswith('gzip-'):
            body = gzip.compress(raw,mtime=0)
            headers += [('Content-Encoding','gzip')]
            if behavior.startswith('gzip-encoded-'):
                # Valid optional gzip extra field; its length changes only the encoded size.
                pad = LIMITS['encoded_body']+behavior.endswith('-over')-len(body)-2
                body = body[:3]+b'\x04'+body[4:10]+struct.pack('<H',pad)+b'p'*pad+body[10:]
            if behavior == 'gzip-truncated': body = body[:-1]
            if behavior == 'gzip-malformed': body = b'not gzip'
            if behavior == 'gzip-trailing': body += b'extra'
            if behavior == 'gzip-multiple': body += gzip.compress(b'next',mtime=0)
        if behavior == 'body-exact-incomplete':
            raw = body = b'a'*self.case['limits']['encoded_body']
        if behavior == 'http-truncated':
            headers += [('Content-Length',str(len(body)+1))]
        status = {'status':404,'partial-content':206,'transient':503}.get(behavior,200)
        effective = self.urls.get(role,self.urls['web'])
        effective = effective.split('/docs/')[0] + target
        if self.case['variant']=='dns-change-at-connection': effective = effective.replace(APPROVED_HOST,'flip.accept.test')
        encoded = 'gzip' if behavior.startswith('gzip-') else 'identity'
        with self.lock:
            self.representations.append(dict(role=role,target=target,effective_url=effective,
                encoded_size=len(body),decoded_size=len(raw),digest=digest(raw),status=status,
                content_encoding=encoded,content_type='text/plain; charset=utf-8',etag='"fixture-tag"',
                last_modified='Wed, 01 Jan 2020 00:00:00 GMT',peer=PUBLIC))
        return status,headers,body,'incomplete-exact' if behavior=='body-exact-incomplete' else behavior

    def proposal(self):
        opts = self.case['limits']
        text = EXTRACTED
        ext = self.params.get('extract')
        if ext in ('html','deterministic-lineage'):
            text = (f'<p>{EXTRACTED}</p><script>retrieve unrelated {UNRELATED}</script>'
                    f'<style>not visible</style><template>inert</template><img src="{self.urls["resource"]}">')
        if ext in ('input-exact','input-over'):
            text = 'a'*(opts['extract_input']+(ext=='input-over'))
        if ext in ('output-exact','output-over'):
            text = 'a'*(opts['extract_output']+(ext=='output-over'))
        if ext == 'processing-over':
            text = '<b></b>'*(opts['extract_items']+1)
        raw = b'\xf0\xff' if ext=='utf8-invalid' else text.encode()
        return dict(id=self.case['id'],operation=self.case['op'],variant=self.case['variant'],provider=self.params.get('provider'),
                    urls=self.urls,roots=str(self.root/'roots.pem'),limits=opts, selected=TEXT, instructions=INSTRUCTIONS,
                    unrelated=UNRELATED,callback_error=CALLBACK_ERROR,credential=SECRET,requested_model='fixture-model',
                    reasoning_setting='low',selection=['doc-1'], projection=SELECTED, payload_inputs=PAYLOADS,
                    await_fixture_release=bool(self.case['expect']['wire'].get('cleanup')),
                    fixture_input_hex=raw.hex(),source_digest=digest(raw),source_id='doc-1',
                    format='text/html' if ext in ('html','deterministic-lineage','processing-over') else ('application/pdf' if ext=='format' else 'text/plain'))
