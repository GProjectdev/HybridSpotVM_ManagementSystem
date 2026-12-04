"""Lifecycle-based cost estimates, not an AWS invoice or enforceable spend cap."""
from .model import instant

def lifecycle_cost(row, config):
    price=float(row.get('price_receipt',{}).get('SpotPrice',config['cost_ceiling_per_instance_hour']))
    gpu=0.;ebs=0.;complete=True;instances=[]
    for iid,r in row.get('instances',{}).items():
        start=r.get('launch_time') or row.get('request_at');end=r.get('terminated_at')
        if not start or not end:
            complete=False;instances.append({'instance_id':iid,'estimated_gpu_usd':None});continue
        seconds=max(60,(instant(end)-instant(start)).total_seconds())
        amount=seconds*price/3600;gpu+=amount
        storage_start=row.get('request_at');storage_end=row.get('cleanup_at')
        storage_seconds=max(60,(instant(storage_end)-instant(storage_start)).total_seconds()) if storage_start and storage_end else None
        storage=storage_seconds*config['root_gib']*config['gp3_usd_gib_month']/(30*24*3600) if storage_seconds is not None else None
        if storage is None:complete=False
        else:ebs+=storage
        instances.append({'instance_id':iid,'estimated_gpu_usd':amount,'launch_to_terminal_seconds':seconds,'estimated_root_gp3_usd':storage})
    return {'cycle_id':row['cycle_id'],'complete_lifecycle_evidence':complete,
        'estimated_gpu_usd':gpu if complete else None,'estimated_gp3_usd':ebs if complete else None,
        'estimated_public_ipv4_usd':0 if not config.get('public_ipv4') else None,
        'instances':instances,'price_assumption':'pre-request Spot price held constant for short probe; reconcile price changes separately',
        'billing_status':'ESTIMATED_NOT_AWS_INVOICE','billing_window_note':'launch/terminal observation bounds; actual EC2 billing boundaries not directly exposed'}
