"""Derived CSV/statistics, never writes to raw evidence."""
import csv
import json
import math
from pathlib import Path
from .model import summary,consecutive_drop,instant
from .storage import atomic,Journal

def write_csv(path, rows, fields):
    with Path(path).open('w',newline='') as f:
        w=csv.DictWriter(f,fieldnames=fields,extrasaction='ignore');w.writeheader()
        for r in rows:w.writerow({k:json.dumps(v,ensure_ascii=False,sort_keys=True) if isinstance(v,(dict,list)) else v for k,v in r.items()})

def describe(values):
    values=sorted(values)
    def q(p):
        if not values:return None
        t=(len(values)-1)*p;i=int(t);return values[i]+(values[min(i+1,len(values)-1)]-values[i])*(t-i)
    return {'n':len(values),'min':min(values) if values else None,'p50':q(.5),'p95':q(.95),'max':max(values) if values else None}

def analyze(work,out,interval):
    work,out=Path(work),Path(out);out.mkdir(parents=True,exist_ok=True)
    # The authoritative results are immutable journal events, not editable result JSON files.
    events=Journal(work/'raw.jsonl').read()
    rows=[e['result'] for e in events if e['kind']=='CYCLE_RESULT']
    rows+= [e['result'] for e in events if e['kind'] in ('PREFLIGHT_BLOCKED','MISSED_SLOT')]
    rows.sort(key=lambda r:r.get('slot',-1))
    ids=[r['cycle_id'] for r in rows if r.get('request_sent')]
    if len(ids)!=len(set(ids)):raise ValueError('DUPLICATE_RESULT_REQUIRES_AUDIT')
    stats=summary(rows);durations={'request_to_cleanup':[],'request_to_acceptance':[],
        'request_to_running':[],'running_to_termination_request':[],'termination_to_terminal':[]}
    for r in rows:
        def elapsed(a,b,key):
            if a and b:durations[key].append((instant(b)-instant(a)).total_seconds())
        elapsed(r.get('request_at'),r.get('cleanup_at'),'request_to_cleanup')
        elapsed(r.get('request_at'),r.get('accepted_at'),'request_to_acceptance')
        for i in r.get('instances',{}).values():
            elapsed(r.get('request_at'),i.get('running_at'),'request_to_running')
            elapsed(i.get('running_at'),i.get('termination_requested_at'),'running_to_termination_request')
            elapsed(i.get('termination_requested_at'),i.get('terminated_at'),'termination_to_terminal')
    stats['durations_seconds']={k:describe(v) for k,v in durations.items()}
    drops=[]
    for a,b in zip(rows,rows[1:]):
        drop,reason=consecutive_drop(a,b,interval)
        drops.append({'from_cycle':a['cycle_id'],'to_cycle':b['cycle_id'],'scheduled_at':b.get('scheduled_at'),
                      'availability_decrease_proxy':drop,'excluded_reason':reason})
    stats['computable_adjacent_differences']=sum(r['excluded_reason'] is None for r in drops)
    stats['noncomputable_adjacent_differences']=sum(r['excluded_reason'] is not None for r in drops)
    stats['risk_model_status']='NO_SARIMA_TRAINING_OR_AUTOMATIC_POLICY_INPUT'
    stats['cost_status']='SDK lifecycle/price estimates are not AWS billing confirmation'
    write_csv(out/'cycles.csv',rows,sorted(set(k for r in rows for k in r)))
    write_csv(out/'availability_differences.csv',drops,['from_cycle','to_cycle','scheduled_at','availability_decrease_proxy','excluded_reason'])
    atomic(out/'statistics.json',stats)
    costs=[r['cost_estimate'] for r in rows if r.get('cost_estimate')]
    write_csv(out/'cost_ledger_estimated.csv',costs,sorted(set(k for r in costs for k in r)))
    # Hourly aggregation requires every expected boundary, including previous-hour endpoint.
    bins={}
    for d in drops:
        if not d.get('scheduled_at'):continue
        hour=instant(d['scheduled_at']).replace(minute=0,second=0,microsecond=0)
        bins.setdefault(hour,[]).append(d)
    hourly=[];complete={}
    for hour,ds in sorted(bins.items()):
        expected=3600//interval
        valid=len(ds)==expected and all(d['excluded_reason'] is None for d in ds)
        total=sum(d['availability_decrease_proxy'] for d in ds) if valid else None
        complete[hour]=total
        from datetime import timedelta
        causal=[complete.get(hour-timedelta(hours=k)) for k in range(3)]
        hourly.append({'utc_hour':hour.isoformat(),'complete':valid,'decrease_count':total,
                       'causal_3h_mean':sum(causal)/3 if all(x is not None for x in causal) else None,
                       'note':'proxy count, not natural preemption rate; no interpolation'})
    write_csv(out/'hourly_proxy.csv',hourly,['utc_hour','complete','decrease_count','causal_3h_mean','note'])
    return stats
