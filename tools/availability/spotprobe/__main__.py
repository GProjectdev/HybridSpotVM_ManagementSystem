"""Offline default; live modes require an explicit hashed paid approval contract."""
import argparse
import json
import signal
import subprocess
import time
from datetime import timedelta
from pathlib import Path
from .model import utcnow,iso,instant,digest
from .storage import atomic,locked,Journal
from .contract import validate,code_sha,ROOT,template,fleet
from .aws import AWS
from .engine import Engine,Blocked
from .report import analyze

def scheduler(config,approval,work,engine,journal,clock=utcnow,sleep=time.sleep):
    work=Path(work);ledger_path=work/'budget.json'
    ledger=json.loads(ledger_path.read_text()) if ledger_path.exists() else {'reserved_upper_usd':0,'cycles':[]}
    start=instant(approval['start_at']);interval=config['interval_seconds']
    # Reservations are deliberately never released automatically, including uncertain outcomes.
    reservation=config['count']*config['cost_ceiling_per_instance_hour']*(config['running_timeout_seconds']+config['cleanup_reserve_seconds']+120)/3600
    for slot in range(approval['max_cycles']):
        if slot in ledger['cycles']:continue
        scheduled=start+timedelta(seconds=slot*interval)
        while clock()<scheduled:
            engine.check_stop();sleep(min(10,(scheduled-clock()).total_seconds()))
        if (clock()-scheduled).total_seconds()>config['grid_tolerance_seconds']:
            journal.append('MISSED_SLOT',result={'kind':'MISSED_SLOT','cycle_id':f"{approval['collection_id']}-{slot:06d}",
                 'slot':slot,'scheduled_at':iso(scheduled),'request_sent':False,'availability_usable':False,'exclusion_reasons':['MISSED_SLOT'],'config_sha256':digest(config)})
            ledger['cycles'].append(slot);atomic(ledger_path,ledger);continue
        if (instant(approval['end_at'])-clock()).total_seconds()<config['cleanup_reserve_seconds']+config['running_timeout_seconds']+120:
            journal.append('APPROVED_LAUNCH_WINDOW_CLOSED',slot=slot,scheduled_at=iso(scheduled),no_observation_imputed=True)
            break
        validate(config,approval,clock())
        if (work/'STOP').exists():raise Blocked('STOP_REQUESTED')
        if engine.s and not engine.s.get('cleanup_complete'):raise Blocked('UNRESOLVED_PREVIOUS_CYCLE')
        if ledger['reserved_upper_usd']+reservation>approval['budget_usd']:raise Blocked('COST_RESERVATION_LIMIT')
        ledger['reserved_upper_usd']+=reservation;ledger['cycles'].append(slot);atomic(ledger_path,ledger)
        journal.append('COST_RESERVATION',slot=slot,reserved_usd=reservation,ledger=ledger,not_aws_billing_cap=True)
        try:result=engine.run_cycle(slot,iso(scheduled))
        except Exception as e:
            journal.append('PREFLIGHT_BLOCKED',result={'kind':'PREFLIGHT_BLOCKED','cycle_id':f"{approval['collection_id']}-{slot:06d}",
                'slot':slot,'scheduled_at':iso(scheduled),'request_sent':False,'availability_usable':False,
                'exclusion_reasons':['PREFLIGHT_BLOCKED'],'failure':type(e).__name__+':'+str(e),'config_sha256':digest(config)})
            raise
        if (work/'STOP').exists():raise Blocked('CYCLE_REQUIRES_RESEARCHER_REVIEW')
    journal.append('STAGE_COMPLETE',next_stage_requires_separate_approval=True)


def watchdog_due(heartbeat,now,approval,config,stop_requested=False):
    stale=heartbeat is None or (now-instant(heartbeat)).total_seconds()>120
    overdue=now>=instant(approval['end_at'])-timedelta(seconds=config['cleanup_reserve_seconds'])
    return stale or overdue or stop_requested

def main():
    p=argparse.ArgumentParser();p.add_argument('command',choices=['validate','render','analyze','run','cleanup','watchdog'])
    p.add_argument('--config',default=str(ROOT/'config/pilot1.json'));p.add_argument('--approval',default=str(ROOT/'config/approval.NOT_APPROVED.json'))
    p.add_argument('--work',default=str(ROOT/'runtime'));p.add_argument('--out',default=str(ROOT/'derived'))
    args=p.parse_args();c=json.loads(Path(args.config).read_text());a=json.loads(Path(args.approval).read_text());w=Path(args.work)
    if args.command=='render':
        print(json.dumps({'config_sha256':digest(c),'code_sha256':code_sha(),'paid_approval':a.get('approved',False),
                          'template':template(c,{**a,'collection_id':'example-pilot'},'example-pilot-000000'),
                          'fleet':fleet(c,{**a,'collection_id':'example-pilot'},'example-pilot-000000','lt-NOT-CREATED')},indent=2));return
    if args.command=='analyze':print(json.dumps(analyze(w,args.out,c['interval_seconds']),indent=2));return
    if args.command=='validate':validate(c,a,utcnow());print('VALID');return
    validate(c,a,utcnow(),cleanup=args.command in ('cleanup','watchdog'))
    w=w/a['collection_id']
    w.mkdir(parents=True,exist_ok=True,mode=0o700)
    if args.command=='watchdog':
        hb=w/'heartbeat.json'
        try:heartbeat=json.loads(hb.read_text())['at'] if hb.exists() else None
        except (ValueError,KeyError):heartbeat=None
        if not watchdog_due(heartbeat,utcnow(),a,c,(w/'STOP').exists()):return
        (w/'STOP').touch(mode=0o600)
        subprocess.run(['systemctl','stop','spot-probe.service'],timeout=120,check=True)
        # Do not delete or relaunch anything if the collector could still be running.
    with locked(ROOT/'runtime-global.lock'):
        # Recovery gets a separate journal: corruption of raw evidence must not block cleanup.
        journal_name='cleanup-recovery.jsonl' if args.command in ('cleanup','watchdog') else 'raw.jsonl'
        j=Journal(w/journal_name);aws=AWS(c['profile'],c['region'],j)
        engine=Engine(c,a,w,aws,j);aws.heartbeat=engine.beat
        if aws.call('get_caller_identity')['Account']!=c['account_id']:raise Blocked('WRONG_ACCOUNT')
        if args.command in ('cleanup','watchdog'):
            if not engine.cleanup():raise Blocked('MANUAL_CLEANUP_REQUIRED')
            return
        def stop(signum,frame):
            (w/'STOP').touch(mode=0o600);raise Blocked('SIGNAL_STOP')
        signal.signal(signal.SIGTERM,stop);signal.signal(signal.SIGINT,stop)
        try:scheduler(c,a,w,engine,j)
        finally:
            # An unknown prior response is never silently converted to clean.
            engine.cleanup()
            analyze(w,args.out,c['interval_seconds'])

if __name__=='__main__':main()
