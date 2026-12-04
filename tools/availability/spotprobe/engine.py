"""One non-overlapping instant probe; durable intent precedes every creation.
All live AWS calls pass through the journal adapter. No implicit launch retries.
"""
import json
import shutil
import subprocess
import time
from datetime import timedelta, timezone
from pathlib import Path
from .aws import APIError
from .contract import validate, template, fleet, owned, tags
from .model import iso, utcnow, instant, digest, classify, validity, quota_usage, quota_evidence
from .storage import atomic

class Blocked(RuntimeError): pass

def flat(reservations): return [i for r in reservations for i in r.get('Instances',[])]

def live_guard():
    for unit in ('availability-collection-watchdog.timer','availability-collection-watchdog.service'):
        # Timer is mandatory. The oneshot service is normally inactive between ticks.
        if unit.endswith('.timer'):
            p=subprocess.run(['systemctl','is-active','--quiet',unit],timeout=10)
            if p.returncode: raise Blocked('INDEPENDENT_WATCHDOG_NOT_ACTIVE')

def launch_template_id(instance):
    # DescribeInstances exposes AWS-owned launch-template identity in reserved tags.
    direct=instance.get('LaunchTemplate',{}).get('LaunchTemplateId')
    reserved={t['Key']:t['Value'] for t in instance.get('Tags',[])}.get('aws:ec2launchtemplate:id')
    if direct and reserved and direct!=reserved:raise Blocked('CONFLICTING_LAUNCH_TEMPLATE_IDENTITY')
    return direct or reserved

def independent_od(i, config):
    allowed=config.get('independent_od_instances', {})
    return (i.get('InstanceLifecycle','on-demand')=='on-demand'
            and allowed.get(i.get('InstanceId'))==i.get('InstanceType'))

def cluster_idle(config):
    for path in config['kubeconfigs']:
        for resource in ('noderequests','nodeprovisions'):
            p=subprocess.run(['kubectl','--kubeconfig',path,'get',resource,'-A','-o','json','--request-timeout=10s'],
                             capture_output=True,text=True,timeout=15)
            if p.returncode: raise Blocked('KUBERNETES_EXCLUSION_UNVERIFIED:'+resource)
            if json.loads(p.stdout).get('items'): raise Blocked('E1_E2_RESOURCE_EXISTS:'+resource)
        if config.get('check_trainingruns'):
            p=subprocess.run(['kubectl','--kubeconfig',path,'get','trainingruns','-A','-o','json','--request-timeout=10s'],capture_output=True,text=True,timeout=15)
            if p.returncode:raise Blocked('TRAININGRUN_EXCLUSION_UNVERIFIED')
            for r in json.loads(p.stdout).get('items',[]):
                if r.get('spec',{}).get('suspend'):continue
                entry=config.get('completed_run_exceptions',{}).get(r['metadata']['uid'])
                if entry != digest(r['spec']):raise Blocked('ACTIVE_TRAININGRUN:'+r['metadata']['name'])
                ev=r.get('status',{}).get('completionEvidence',{})
                if ev.get('runUID')!=r['metadata']['uid'] or ev.get('runtime',{}).get('phase')!='Completed':raise Blocked('COMPLETION_EVIDENCE_MISSING')

class Engine:
    def __init__(self,config,approval,work,aws,journal,*,clock=utcnow,sleep=time.sleep,
                 guard=live_guard,exclusive=cluster_idle):
        self.c,self.a,self.work,self.aws,self.j=config,approval,Path(work),aws,journal
        self.clock,self.sleep,self.guard,self.exclusive=clock,sleep,guard,exclusive
        self.work.mkdir(parents=True,exist_ok=True,mode=0o700)
        self.state_path=self.work/'state.json'
        self.s=json.loads(self.state_path.read_text()) if self.state_path.exists() else {}
    def save(self): atomic(self.state_path,self.s)
    def beat(self): atomic(self.work/'heartbeat.json',{'at':iso(self.clock())})
    def check_stop(self):
        self.beat()
        if (self.work/'STOP').exists(): raise Blocked('STOP_REQUESTED')
        if self.clock()>=instant(self.a['end_at'])-timedelta(seconds=self.c['cleanup_reserve_seconds']): raise Blocked('CLEANUP_DEADLINE')
    def inventory(self):
        instances=flat(self.aws.pages('describe_instances','Reservations'))
        requests=self.aws.pages('describe_spot_instance_requests','SpotInstanceRequests')
        # This API omits instant fleets unless IDs are supplied; do not claim global absence.
        fleets=self.aws.pages('describe_fleets','Fleets')
        legacy=self.aws.pages('describe_spot_fleet_requests','SpotFleetRequestConfigs')
        types=set(i['InstanceType'] for i in instances if i.get('InstanceLifecycle')=='spot' and i['State']['Name']!='terminated')
        types.update(r.get('LaunchSpecification',{}).get('InstanceType') for r in requests if r.get('State') not in ('closed','cancelled','failed'))
        types.discard(None)
        vcpu={}
        if types:
            vcpu={t['InstanceType']:t['VCpuInfo']['DefaultVCpus'] for t in self.aws.call('describe_instance_types',InstanceTypes=sorted(types))['InstanceTypes']}
        usage=quota_usage(instances,requests,vcpu)
        return instances,requests,fleets,legacy,usage
    def preflight(self):
        validate(self.c,self.a,self.clock());self.check_stop();self.guard();self.exclusive(self.c)
        if self.s and not self.s.get('cleanup_complete'): raise Blocked('PRIOR_CYCLE_UNCLEAN_OR_UNRESOLVED')
        if self.aws.call('get_caller_identity')['Account']!=self.c['account_id']: raise Blocked('WRONG_ACCOUNT')
        if shutil.disk_usage(self.work).free < self.c['min_log_free_gib']*1024**3: raise Blocked('LOG_SPACE')
        instances,requests,fleets,legacy,usage=self.inventory()
        self.j.append('QUOTA_PREFLIGHT',usage=usage,requested_vcpu=self.c['count']*8,
                      instant_fleet_listing_caveat='unfiltered DescribeFleets omits instant fleets')
        if usage['estimated_vcpu']+self.c['count']*8>32: raise Blocked('QUOTA_RESERVATION_INSUFFICIENT')
        # Exclude any active regional G/VT experiment, even OD; stopped OD machines are untouched.
        active=[i for i in instances if i['State']['Name'] not in ('terminated','stopped') and i['InstanceType'].startswith(('g','vt')) and not independent_od(i,self.c)]
        pending=[r for r in requests if r.get('State') not in ('closed','cancelled','failed')]
        if active or pending or any(f.get('FleetState') not in ('deleted','deleted_running','deleted_terminating') for f in fleets) or any(f.get('SpotFleetRequestState') not in ('cancelled','cancelled_running','cancelled_terminating') for f in legacy):
            raise Blocked('EXISTING_GPU_OR_UNCLEARED_REQUEST_OR_FLEET')
        image=self.aws.call('describe_images',ImageIds=[self.c['ami']])['Images']
        if len(image)!=1 or image[0].get('OwnerId')!=self.c['ami_owner'] or image[0].get('State')!='available' or image[0].get('Architecture')!='x86_64': raise Blocked('AMI_MISMATCH')
        subnet=self.aws.call('describe_subnets',SubnetIds=[self.c['subnet']])['Subnets'][0]
        sg=self.aws.call('describe_security_groups',GroupIds=[self.c['security_group']])['SecurityGroups'][0]
        if subnet['AvailabilityZoneId']!=self.c['az_id'] or subnet['AvailabilityZone']!=self.c['az'] or subnet['VpcId']!=sg['VpcId'] or subnet['AvailableIpAddressCount']<self.c['count']: raise Blocked('NETWORK_MISMATCH')
        prices=self.aws.call('describe_spot_price_history',InstanceTypes=[self.c['instance_type']],
             ProductDescriptions=['Linux/UNIX'],AvailabilityZone=self.c['az'],StartTime=iso(self.clock()-timedelta(hours=1)),EndTime=iso(self.clock()))['SpotPriceHistory']
        if not prices: raise Blocked('PRICE_UNVERIFIED')
        price=max(prices,key=lambda x:instant(x['Timestamp']))
        if float(price['SpotPrice'])>self.c['price_limit_usd_hour']: raise Blocked('OPERATIONAL_PRICE_GUARD')
        return usage,price
    def discover(self):
        cycle=self.s['cycle_id']
        filters=[{'Name':'tag:'+t['Key'],'Values':[t['Value']]} for t in tags(self.c,self.a,cycle)]
        found=flat(self.aws.pages('describe_instances','Reservations',Filters=filters))
        for i in found:
            if not owned(i,self.c,self.a,cycle) or launch_template_id(i)!=self.s.get('template_id') or i['InstanceType']!=self.c['instance_type'] or i['Placement']['AvailabilityZone']!=self.c['az'] or i.get('InstanceLifecycle')!='spot':
                raise Blocked('OWNERSHIP_CONFLICT')
            rec=self.s['instances'].setdefault(i['InstanceId'],{'first_seen_at':iso(self.clock())})
            rec.update({'state':i['State']['Name'],'launch_time':i.get('LaunchTime'),
                'request_id':i.get('SpotInstanceRequestId'),
                'volume_ids':sorted(set(rec.get('volume_ids',[])+[b['Ebs']['VolumeId'] for b in i.get('BlockDeviceMappings',[]) if 'Ebs' in b])),
                'eni_ids':sorted(set(rec.get('eni_ids',[])+[n['NetworkInterfaceId'] for n in i.get('NetworkInterfaces',[])]))})
            if i['State']['Name']=='running' and not rec.get('running_at'):rec['running_at']=iso(self.clock())
            if i['State']['Name']=='terminated' and not rec.get('terminated_at'):rec['terminated_at']=iso(self.clock())
        self.save();return found
    def terminate(self,ids):
        if not ids:return
        self.j.append('TERMINATION_INTENT',instance_ids=ids)
        self.aws.call('terminate_instances',InstanceIds=ids,**({'SkipOsShutdown':True} if self.c.get('skip_os_shutdown') else {}))
        for i in ids:self.s['instances'][i].setdefault('termination_requested_at',iso(self.clock()))
        self.save()
    def run_cycle(self,slot,scheduled_at):
        usage,price=self.preflight()
        cycle=f"{self.a['collection_id']}-{slot:06d}"
        if (self.work/f'{cycle}.result.json').exists():raise Blocked('DUPLICATE_CYCLE')
        self.s={'cycle_id':cycle,'slot':slot,'scheduled_at':scheduled_at,'config_sha256':digest(self.c),
                'started_at':iso(self.clock()),'started_at_kst':self.clock().astimezone(timezone(timedelta(hours=9))).isoformat(),
                'on_grid':abs((self.clock()-instant(scheduled_at)).total_seconds())<=self.c['grid_tolerance_seconds'],
                'quota_before':usage,'price_receipt':price,'instances':{},'request_sent':False,
                'cleanup_complete':False,'fleet_response_resolved':False,'response':{},'request_result':'TIMEOUT_OR_UNKNOWN'}
        self.save();unknown=False;failure=None
        try:
            self.check_stop()
            self.s['phase']='CREATE_TEMPLATE';self.s['template_intent']=template(self.c,self.a,cycle);self.save()
            lt=self.aws.call('create_launch_template',**self.s['template_intent'])
            self.s['template_id']=lt['LaunchTemplate']['LaunchTemplateId'];self.save()
            self.check_stop()
            self.s['fleet_intent']=fleet(self.c,self.a,cycle,self.s['template_id'])
            self.s['phase']='CREATE_FLEET';self.s['request_sent']=True;self.s['request_at']=iso(self.clock());self.save()
            response=self.aws.call('create_fleet',**self.s['fleet_intent'])
            self.s['response']=response;self.s['fleet_id']=response.get('FleetId')
            self.s['accepted_at']=iso(self.clock())
            self.s['fleet_response_resolved']=bool(response.get('FleetId') or (response.get('Errors') and not response.get('Instances')))
            self.s['phase']='OBSERVE';self.save()
            if not self.s['fleet_response_resolved']:raise Blocked('MALFORMED_CREATE_FLEET_RESPONSE')
            expected={i for block in response.get('Instances',[]) for i in block.get('InstanceIds',[])}
            self.s['response_instance_ids']=sorted(expected);self.save()
            until=min(self.clock()+timedelta(seconds=self.c['running_timeout_seconds']),instant(self.a['end_at'])-timedelta(seconds=self.c['cleanup_reserve_seconds']))
            while self.clock()<until:
                self.check_stop();self.discover()
                # Do not keep an already-running probe alive while waiting for other instances.
                self.terminate([i for i,r in self.s['instances'].items() if r['state']=='running' and not r.get('termination_requested_at')])
                if expected.issubset(self.s['instances']) and all(self.s['instances'][i].get('running_at') for i in expected): break
                self.sleep(self.c['poll_seconds'])
            if expected-set(self.s['instances']):unknown=True;failure='RESPONSE_INSTANCE_NOT_OBSERVED'
            if any(not r.get('running_at') for r in self.s['instances'].values()): failure='RUNNING_NOT_CONFIRMED'
        except APIError as e:
            failure=str(e);self.s['operation_error']=e.response
            # Preserve the launch response when a later observation/termination call fails.
            if self.s.get('phase') in ('CREATE_TEMPLATE','CREATE_FLEET'):
                self.s['response']=e.response
                unknown=e.response.get('ResponseMetadata',{}).get('HTTPStatusCode',500)>=500
                self.s['fleet_response_resolved']=not unknown
            self.save()
        except Exception as e:
            unknown=self.s.get('request_sent',False) and not self.s.get('fleet_response_resolved');failure=type(e).__name__+':'+str(e)
            self.j.append('CYCLE_EXCEPTION',cycle_id=cycle,error=failure)
        finally:
            self.s['failure']=failure;self.s['transport_unknown']=unknown;self.save()
            try:clean=self.cleanup()
            except Exception as e:
                clean=False;self.j.append('CLEANUP_EXCEPTION',cycle_id=cycle,error=type(e).__name__+':'+str(e))
            result=classify(self.s.get('response'),self.c['count'],list(self.s['instances']),transport_unknown=unknown)
            result.update(validity(result,all_running=all(r.get('running_at') for r in self.s['instances'].values()),cleanup_ok=clean,
                protocol_validated=self.a.get('observation_definition_validated',False),exact_partial_protocol=self.a.get('exact_partial_protocol_approved',False)))
            result.update({k:self.s.get(k) for k in ('cycle_id','slot','scheduled_at','started_at','started_at_kst','config_sha256','on_grid','request_sent','request_at','accepted_at','cleanup_at','failure')})
            result.update({'client_token':cycle+'-fleet','request_id':self.s.get('response',{}).get('ResponseMetadata',{}).get('RequestId'),
                'http_status':self.s.get('response',{}).get('ResponseMetadata',{}).get('HTTPStatusCode'),
                'quota':quota_evidence(result,usage,self.c['count']*8),'instances':self.s['instances'],
                'cleanup_result':'COMPLETE' if clean else 'CLEANUP_ERROR','all_owned_resources_cleaned':clean,
                'raw_response':self.s.get('response'), 'price_receipt':price, 'quota_backend_release_at':None,
                'spot_request_statuses':self.s.get('spot_request_statuses',{}),
                'aws_status_codes':[v.get('Code') for v in self.s.get('spot_request_statuses',{}).values()],
                'aws_status_messages':[v.get('Message') for v in self.s.get('spot_request_statuses',{}).values()]})
            from .cost import lifecycle_cost
            result['cost_estimate']=lifecycle_cost(result,self.c)
            self.j.append('CYCLE_RESULT',result=result);atomic(self.work/f'{cycle}.result.json',result)
        if not clean or unknown or failure or result['request_result']=='TIMEOUT_OR_UNKNOWN' or any(k in result['failure_categories'] for k in ('QUOTA_EXCEEDED','PERMISSION_ERROR','CONFIGURATION_ERROR','PRICE_CONSTRAINT','TIMEOUT_OR_UNKNOWN')):
            (self.work/'STOP').touch(mode=0o600)
        return result
    def cleanup(self):
        """Cleanup never creates resources and remains permitted after deadline.
        Missing ownership proof or ambiguous create response blocks later launches.
        """
        if not self.s or self.s.get('cleanup_complete'):return True
        cycle=self.s['cycle_id'];until=self.clock()+timedelta(seconds=self.c['cleanup_reserve_seconds'])
        if not self.s.get('template_id') and self.s.get('template_intent'):
            try:
                ls=self.aws.call('describe_launch_templates',LaunchTemplateNames=[cycle])['LaunchTemplates']
                if len(ls)!=1 or not owned(ls[0],self.c,self.a,cycle):raise Blocked('TEMPLATE_OWNERSHIP')
                self.s['template_id']=ls[0]['LaunchTemplateId'];self.save()
            except APIError as e:
                if e.response.get('Error',{}).get('Code')!='InvalidLaunchTemplateName.NotFoundException':raise
        fleet_deleted=False;stable=0
        while self.clock()<until:
            self.beat();self.discover()
            self.terminate([i for i,r in self.s['instances'].items() if r['state'] not in ('terminated','shutting-down')])
            fid=self.s.get('fleet_id')
            if fid and not fleet_deleted:
                try:
                    fs=self.aws.call('describe_fleets',FleetIds=[fid])['Fleets']
                    if len(fs)!=1 or not owned(fs[0],self.c,self.a,cycle) or fs[0].get('ClientToken')!=cycle+'-fleet':raise Blocked('FLEET_OWNERSHIP')
                    deleted=self.aws.call('delete_fleets',FleetIds=[fid],TerminateInstances=True)
                    if deleted.get('UnsuccessfulFleetDeletions'):raise Blocked('FLEET_DELETE_FAILED')
                    fleet_deleted=True
                except APIError as e:
                    if e.response.get('Error',{}).get('Code') not in ('InvalidFleetId.NotFound',):raise
                    fleet_deleted=True
            request_ids=sorted({r['request_id'] for r in self.s['instances'].values() if r.get('request_id')})
            request_ok=True
            if request_ids:
                rs=self.aws.call('describe_spot_instance_requests',SpotInstanceRequestIds=request_ids)['SpotInstanceRequests']
                if set(r['SpotInstanceRequestId'] for r in rs)!=set(request_ids):request_ok=False
                for r in rs:
                    if r.get('InstanceId') not in self.s['instances']:raise Blocked('SPOT_REQUEST_OWNERSHIP')
                    self.j.append('SPOT_REQUEST_STATUS',cycle_id=cycle,request=r)
                    self.s.setdefault('spot_request_statuses',{})[r['SpotInstanceRequestId']]=r.get('Status',{});self.save()
                    if r.get('State') not in ('closed','cancelled','failed'):
                        self.aws.call('cancel_spot_instance_requests',SpotInstanceRequestIds=[r['SpotInstanceRequestId']]);request_ok=False
            filters=[{'Name':'tag:'+t['Key'],'Values':[t['Value']]} for t in tags(self.c,self.a,cycle)]
            vols=self.aws.pages('describe_volumes','Volumes',Filters=filters)
            enis=self.aws.pages('describe_network_interfaces','NetworkInterfaces',Filters=filters)
            # Verify receipt IDs separately; tag disappearance is not deletion evidence.
            for op,key,idkey,ids in [('describe_volumes','Volumes','volume-id',{v for r in self.s['instances'].values() for v in r.get('volume_ids',[])}),
                                    ('describe_network_interfaces','NetworkInterfaces','network-interface-id',{v for r in self.s['instances'].values() for v in r.get('eni_ids',[])})]:
                if ids:
                    extra=self.aws.pages(op,key,Filters=[{'Name':idkey,'Values':sorted(ids)}])
                    if key=='Volumes':vols.extend(extra)
                    else:enis.extend(extra)
            # Detached, owned ENIs can outlive instance termination. Never delete attached/foreign ENIs.
            receipt_enis={v for r in self.s['instances'].values() for v in r.get('eni_ids',[])}
            if self.s['instances'] and all(r['state']=='terminated' for r in self.s['instances'].values()):
                for eni in {v.get('NetworkInterfaceId'):v for v in enis}.values():
                    eid=eni.get('NetworkInterfaceId')
                    if (eid in receipt_enis and owned(eni,self.c,self.a,cycle) and eni.get('Status')=='available'
                            and not eni.get('Attachment') and not eni.get('RequesterManaged')):
                        self.j.append('DETACHED_ENI_DELETE_INTENT',network_interface_id=eid)
                        try:self.aws.call('delete_network_interface',NetworkInterfaceId=eid)
                        except APIError as e:
                            if e.response.get('Error',{}).get('Code')!='InvalidNetworkInterfaceID.NotFound':raise
            expected=set(self.s.get('response_instance_ids',[]))
            all_terminal=expected.issubset(self.s['instances']) and all(r['state']=='terminated' for r in self.s['instances'].values())
            known_outcome=self.s.get('fleet_response_resolved') or not self.s.get('request_sent')
            clear=all_terminal and request_ok and not vols and not enis and (not fid or fleet_deleted) and known_outcome
            stable=stable+1 if clear else 0
            if stable>=2:
                tid=self.s.get('template_id')
                if tid:
                    try:
                        ts=self.aws.call('describe_launch_templates',LaunchTemplateIds=[tid])['LaunchTemplates']
                        if len(ts)!=1 or not owned(ts[0],self.c,self.a,cycle):raise Blocked('TEMPLATE_OWNERSHIP')
                        self.aws.call('delete_launch_template',LaunchTemplateId=tid)
                    except APIError as e:
                        if e.response.get('Error',{}).get('Code')!='InvalidLaunchTemplateId.NotFound':raise
                self.s['cleanup_complete']=True;self.s['cleanup_at']=iso(self.clock());self.save()
                self.j.append('CLEANUP_VERIFIED',cycle_id=cycle,quota_backend_release_at=None,stable_observations=stable)
                return True
            self.sleep(self.c['poll_seconds'])
        self.s['cleanup_complete']=False;self.save();(self.work/'STOP').touch(mode=0o600)
        self.j.append('CLEANUP_UNRESOLVED',cycle_id=cycle,state=self.s)
        return False
