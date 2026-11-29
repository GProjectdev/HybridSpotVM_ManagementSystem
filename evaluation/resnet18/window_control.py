"""Publish a single immutable observation deadline from all-rank live step receipts.

This is a local file operation; it does not start workloads or create resources.
The caller must collect fresh Pod-UID-bound receipts from the current Run and
mount the resulting file read-only, outside checkpoint/restore directories.
"""
import argparse,json,os,pathlib,tempfile,time
from datetime import datetime
from observation_window import validate_window


def control_from_receipts(roster, receipts, duration_seconds, now):
    if type(duration_seconds) is not int or not 60<=duration_seconds<=18000:
        raise ValueError('invalid observation duration')
    run=roster['run_id'];world=roster['world_size'];uids=roster['rank_pod_uids']
    if type(world) is not int or not 1<=world<=128 or set(uids)!=set(map(str,range(world))) or len(set(uids.values()))!=world or not all(uids.values()):
        raise ValueError('complete unique current rank/Pod roster required')
    first={}
    for r in receipts:
        rank=r.get('rank');rank_key=str(rank)
        if r.get('run_id')!=run or r.get('event')!='step' or r.get('pod_uid')!=uids.get(rank_key) or r.get('world_size')!=world:
            continue
        if type(rank) is not int or type(r.get('global_step')) is not int or r['global_step']<1:continue
        ts=datetime.fromisoformat(r['timestamp'].replace('Z','+00:00'))
        if ts.tzinfo is None:raise ValueError('timezone required')
        value=ts.timestamp()
        if value>now+2:raise ValueError('future step receipt / clock offset')
        first[rank]=min(first.get(rank,value),value)
    if set(first)!=set(range(world)):raise ValueError('not all ranks have live optimizer progress')
    start=max(first.values())
    if not 0<=now-start<=120:raise ValueError('start receipt stale; do not shift anchor forward')
    return validate_window({'schema_version':1,'run_id':run,'world_size':world,'clock':'UTC-unix-seconds','start_unix_seconds':start,'end_unix_seconds':start+duration_seconds,'rank_pod_uids':uids,'anchor':'latest first positive optimizer receipt across all current ranks'},run,world)


def publish_once(path, data):
    path=pathlib.Path(path)
    if not path.is_absolute():raise ValueError('absolute shared control path required')
    # Hard-link publication is atomic and fails when the destination exists.
    # A restarted runner never shifts the existing deadline after rollback.
    fd,tmp=tempfile.mkstemp(prefix='.window-',dir=path.parent)
    try:
        with os.fdopen(fd,'w') as f:
            json.dump(data,f,sort_keys=True,allow_nan=False);f.write('\n');f.flush();os.fsync(f.fileno())
        os.chmod(tmp,0o444);os.link(tmp,path)
        dfd=os.open(path.parent,os.O_RDONLY)
        try:os.fsync(dfd)
        finally:os.close(dfd)
    finally:os.unlink(tmp)


def main():
    p=argparse.ArgumentParser(description=__doc__);p.add_argument('--roster',required=True);p.add_argument('--receipts',required=True);p.add_argument('--duration-seconds',type=int,required=True);p.add_argument('--output',required=True);a=p.parse_args()
    roster=json.loads(pathlib.Path(a.roster).read_text());receipts=[json.loads(x) for x in pathlib.Path(a.receipts).read_text().splitlines() if x.strip()]
    data=control_from_receipts(roster,receipts,a.duration_seconds,time.time());publish_once(a.output,data)
    print(json.dumps(data,sort_keys=True))
if __name__=='__main__':main()
