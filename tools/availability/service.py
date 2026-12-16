#!/usr/bin/env python3
"""Authenticated durable collection queue. No caller-provided commands/approvals.

Data Ready is independent from job Completed. Strictly censored allocation
observations cannot be silently promoted to preemption/availability samples.
"""
import argparse
import hashlib
import hmac
import json
import os
import re
import signal
import ssl
import subprocess
import sys
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.request import Request, urlopen
from spotprobe.model import digest, instant, iso, utcnow, consecutive_drop
from spotprobe.storage import atomic, locked, Journal
from spotprobe.contract import ROOT, validate
from spotprobe.report import analyze

DEFINITION='strict-single-pool-instant-probe-count-not-natural-preemption'
KEY=re.compile(r'^[a-zA-Z0-9_-]{1,80}$')
HEX=re.compile(r'^[a-f0-9]{64}$')

def target(c):
    return dict(provider='AWS',region=c['region'],availabilityZone=c['az'],instanceType=c['instance_type'])

def read(path):return json.loads(Path(path).read_text())

def inspect_data(work, interval, minimum, history, out):
    """Only the latest uninterrupted, valid suffix can feed a forecast.
    Do not splice across missing/censored slots, or fill a missing count with zero.
    """
    events=Journal(Path(work)/'raw.jsonl').read()
    rows=[e['result'] for e in events if e['kind'] in ('CYCLE_RESULT','MISSED_SLOT','PREFLIGHT_BLOCKED')]
    rows.sort(key=lambda r:r.get('slot',-1))
    suffix=[];seen=set()
    for row in rows:
        identity=row.get('cycle_id')
        if identity in seen:raise ValueError('DUPLICATE_CYCLE')
        seen.add(identity)
        valid=(row.get('availability_usable') is True and not row.get('observation_censored')
               and not row.get('supply_right_censored') and row.get('all_owned_resources_cleaned') is True
               and row.get('on_grid') is True and type(row.get('availability_count')) is int
               and row['availability_count']>=0)
        if not valid:suffix=[];continue
        if suffix and consecutive_drop(suffix[-1],row,interval)[1] is not None:suffix=[]
        suffix.append(row)
    duration=int((instant(suffix[-1]['scheduled_at'])-instant(suffix[0]['scheduled_at'])).total_seconds()) if len(suffix)>1 else 0
    result={'validSamples':len(suffix),'historySeconds':duration,'latestSampleAt':suffix[-1]['scheduled_at'] if suffix else '',
            'definition':DEFINITION,'dataSHA256':'','phase':'InsufficientData'}
    if len(suffix)>=minimum and duration>=history:
        # Group proxy: no division by the requested fleet size. It is not a
        # claim about natural preemptions; source metadata carries the definition.
        trace={'data':[x['availability_count'] for x in suffix],
               'risk_population':1,'metadata':{'gap_seconds':interval,'start_time':suffix[0]['scheduled_at'],
               'definition':DEFINITION,'hazardBasis':'group-proxy','requested_count':suffix[0]['requested_count'],
               'sourceJournalSHA256':hashlib.sha256((Path(work)/'raw.jsonl').read_bytes()).hexdigest()}}
        result['dataSHA256']=digest(trace);result['phase']='Ready'
        atomic(Path(out)/'availability.json',trace)
    return result

class Store:
    def __init__(self,config):
        self.config=config;self.root=Path(config['stateDir']).resolve();self.root.mkdir(parents=True,exist_ok=True,mode=0o700)
        self.jobs=self.root/'jobs';self.jobs.mkdir(exist_ok=True,mode=0o700)
    def dataset(self,key):
        if not isinstance(key,str) or not KEY.fullmatch(key) or key not in self.config['datasets']:raise ValueError('UNKNOWN_DATASET')
        d=self.config['datasets'][key];c=read(d['configFile']);a=read(d['approvalFile'])
        return d,c,a
    def submit(self,key,body):
        if not HEX.fullmatch(key) or digest(body)!=key:raise ValueError('REQUEST_ID_MISMATCH')
        if type(body.get('minSamples')) is not int or not 2<=body['minSamples']<=1000000 or type(body.get('minHistorySeconds')) is not int or not 1<=body['minHistorySeconds']<=366*86400:raise ValueError('HISTORY_REQUIREMENTS')
        d,c,a=self.dataset(body.get('datasetKey'))
        if body.get('target')!=target(c):raise ValueError('TARGET_MISMATCH')
        # Same configured contract shares one job across profiles, not one paid
        # run per reconcile. Operators must issue a new contract for a new run.
        jid=digest({'dataset':body['datasetKey'],'config':digest(c),'approval':digest(a)})
        path=self.jobs/(jid+'.json')
        with locked(self.root/'queue.lock'):
            if not path.exists():
                atomic(self.root/'contracts'/jid/'config.json',c)
                atomic(self.root/'contracts'/jid/'approval.json',a)
                atomic(path,{'id':jid,'datasetKey':body['datasetKey'],'configSHA256':digest(c),'approvalSHA256':digest(a),'phase':'Queued','createdAt':iso(utcnow())})
        return self.status(jid,body['minSamples'],body['minHistorySeconds'])
    def status(self,jid,minimum=2,history=1):
        if not HEX.fullmatch(jid):raise ValueError('JOB_ID')
        job=read(self.jobs/(jid+'.json'));d,c,a=self.dataset(job['datasetKey'])
        if digest(c)!=job['configSHA256'] or digest(a)!=job['approvalSHA256']:raise ValueError('CONTRACT_CHANGED')
        work=self.root/'runtime'/a['collection_id'];out=self.root/'derived'/jid
        result={'requestId':jid,'datasetKey':job['datasetKey'],'target':target(c),'phase':job['phase'],
                'validSamples':0,'historySeconds':0,'latestSampleAt':'','dataSHA256':'','definition':DEFINITION}
        if (work/'raw.jsonl').exists():
            # Serialize journal reads against appends; original bytes stay unchanged.
            with locked(str(work/'raw.jsonl')+'.lock'):
                metrics=inspect_data(work,c['interval_seconds'],minimum,history,out)
            result.update(metrics)
            result['jobPhase']=job['phase']
            if job['phase'] in ('Blocked','CleanupFailed','AwaitingAuthorization'):result['phase']=job['phase']
        return result
    def verify(self,job,cleanup=False):
        jid=job['id']
        if not HEX.fullmatch(jid):raise ValueError('JOB_ID')
        d={'configFile':str(self.root/'contracts'/jid/'config.json'),
           'approvalFile':str(self.root/'contracts'/jid/'approval.json')}
        c,a=read(d['configFile']),read(d['approvalFile'])
        if digest(c)!=job['configSHA256'] or digest(a)!=job['approvalSHA256']:raise ValueError('SNAPSHOT_CHANGED')
        if not cleanup:
            _,current,approval=self.dataset(job['datasetKey'])
            if digest(current)!=digest(c) or digest(approval)!=digest(a):raise ValueError('CONTRACT_CHANGED')
        return d,c,a
    def command(self,d,command):
        return [sys.executable,'-m','spotprobe',command,'--config',d['configFile'],'--approval',d['approvalFile'],
                '--work',str(self.root/'runtime'),'--out',str(self.root/'derived')]
    def recover(self,job):
        d,c,a=self.verify(job,cleanup=True)
        work=self.root/'runtime'/a['collection_id'];work.mkdir(parents=True,exist_ok=True,mode=0o700)
        (work/'STOP').touch(mode=0o600)
        pid=job.get('pid');start=job.get('pidStart')
        if pid and start and proc_start(pid)==start:
            os.kill(pid,signal.SIGTERM)
            for _ in range(30):
                if proc_start(pid)!=start:break
                time.sleep(1)
            if proc_start(pid)==start:os.kill(pid,signal.SIGKILL)
        # Cleanup command uses engine ownership checks and its global lock.
        with (self.root/'recovery.log').open('ab') as log:
            p=subprocess.run(self.command(d,'cleanup'),cwd=ROOT,stdout=log,stderr=log,timeout=900)
        job['phase']='Blocked' if p.returncode==0 else 'CleanupFailed'
        job['finishedAt']=iso(utcnow());atomic(self.jobs/(job['id']+'.json'),job)
    def worker(self):
        with locked(self.root/'worker.lock'):
            for path in sorted(self.jobs.glob('*.json')):
                job=read(path)
                if job['phase']=='Running':self.recover(job);return
                # Unresolved cleanup stops the entire queue.
                if job['phase']=='CleanupFailed':return
            for path in sorted(self.jobs.glob('*.json')):
                job=read(path)
                if job['phase']!='Queued':continue
                d,c,a=self.verify(job)
                try:validate(c,a,utcnow())
                except (ValueError,KeyError):
                    job['phase']='AwaitingAuthorization';atomic(path,job);continue
                job['phase']='Running';job['startedAt']=iso(utcnow());atomic(path,job)
                with (self.root/(job['id']+'.log')).open('ab') as log:
                    p=subprocess.Popen(self.command(d,'run'),cwd=ROOT,stdout=log,stderr=log)
                    job['pid']=p.pid;job['pidStart']=proc_start(p.pid);atomic(path,job)
                    try:p.wait(timeout=max(1,(instant(a['end_at'])-utcnow()).total_seconds())+30)
                    except subprocess.TimeoutExpired:self.recover(job);return
                # Always independently recheck cleanup, including nonzero exit.
                with (self.root/(job['id']+'.log')).open('ab') as log:
                    clean=subprocess.run(self.command(d,'cleanup'),cwd=ROOT,stdout=log,stderr=log,timeout=900)
                job['phase']='CleanupFailed' if clean.returncode else ('Completed' if p.returncode==0 else 'Blocked')
                job['finishedAt']=iso(utcnow());atomic(path,job)
                return
    def watchdog(self):
        # Independent timer: does not need the worker lock, which may be held
        # by a hung worker. Never starts a paid probe.
        for path in self.jobs.glob('*.json'):
            job=read(path)
            if job['phase']!='Running':continue
            d,c,a=self.verify(job,cleanup=True);work=self.root/'runtime'/a['collection_id']
            try:heartbeat=instant(read(work/'heartbeat.json')['at'])
            except (OSError,ValueError,KeyError):heartbeat=instant(job['startedAt'])
            if (utcnow()-heartbeat).total_seconds()>120 or utcnow()>=instant(a['end_at']):self.recover(job)

def proc_start(pid):
    try:return Path(f'/proc/{pid}/stat').read_text().rsplit(')',1)[1].split()[19]
    except (OSError,IndexError):return None

def serve(store,host,port,cert,key,token_file):
    token=Path(token_file).read_text().strip()
    if len(token)<24:raise ValueError('AUTH_TOKEN_TOO_SHORT')
    class Handler(BaseHTTPRequestHandler):
        def log_message(self,*args):pass
        def do_PUT(self):
            if not hmac.compare_digest(self.headers.get('Authorization',''),'Bearer '+token):self.send_error(401);return
            prefix='/v1/collections/'
            if not self.path.startswith(prefix) or not HEX.fullmatch(self.path[len(prefix):]):self.send_error(404);return
            try:
                size=int(self.headers.get('Content-Length','0'))
                if not 0<size<=8192:raise ValueError('BODY_SIZE')
                body=json.loads(self.rfile.read(size));result=store.submit(self.path[len(prefix):],body)
            except (ValueError,KeyError,TypeError,FileNotFoundError):self.send_error(400,'Invalid collection request or contract');return
            except Exception:self.send_error(503,'Collection evidence unavailable');return
            data=json.dumps(result).encode();self.send_response(200 if result['phase']=='Ready' else 202)
            self.send_header('Content-Type','application/json');self.send_header('Content-Length',str(len(data)));self.end_headers();self.wfile.write(data)
    server=ThreadingHTTPServer((host,port),Handler)
    tls=ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER);tls.minimum_version=ssl.TLSVersion.TLSv1_2;tls.load_cert_chain(cert,key)
    server.socket=tls.wrap_socket(server.socket,server_side=True);server.serve_forever()

def main():
    p=argparse.ArgumentParser();p.add_argument('command',choices=['serve','worker','watchdog','request','status'])
    p.add_argument('--config');p.add_argument('--request-file');p.add_argument('--endpoint');p.add_argument('--token-file');p.add_argument('--ca-file')
    p.add_argument('--cert');p.add_argument('--key');p.add_argument('--host',default='127.0.0.1');p.add_argument('--port',type=int,default=8443);p.add_argument('--job')
    a=p.parse_args()
    if a.command=='request':
        if not a.endpoint or not a.endpoint.startswith('https://'):p.error('HTTPS endpoint required')
        body=read(a.request_file);data=json.dumps(body).encode();token=Path(a.token_file).read_text().strip()
        req=Request(a.endpoint.rstrip('/')+'/v1/collections/'+digest(body),data=data,method='PUT',headers={'Authorization':'Bearer '+token,'Content-Type':'application/json'})
        with urlopen(req,context=ssl.create_default_context(cafile=a.ca_file),timeout=15) as response:print(response.read().decode())
        return
    store=Store(read(a.config))
    if a.command=='serve':serve(store,a.host,a.port,a.cert,a.key,a.token_file)
    elif a.command=='worker':store.worker()
    elif a.command=='watchdog':store.watchdog()
    else:print(json.dumps(store.status(a.job),indent=2))
if __name__=='__main__':main()
