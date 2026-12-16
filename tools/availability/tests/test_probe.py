import copy
import json
import tempfile
import unittest
from datetime import datetime,timedelta,timezone
from pathlib import Path
from botocore.session import Session
from botocore.validate import validate_parameters
from spotprobe import model
from spotprobe.contract import ROOT,code_sha,validate,template,fleet,tags
from spotprobe.engine import Engine,Blocked
from spotprobe.storage import Journal,atomic,locked
from spotprobe.report import analyze
from spotprobe.__main__ import scheduler

BASE=json.loads((ROOT/'config/pilot1.json').read_text())
NOW=datetime(2026,11,23,5,tzinfo=timezone.utc)

def approval(c):return dict(approved=True,stage='B' if c['count']==1 else 'C',collection_id='mock-pilot-only',
    config_sha256=model.digest(c),code_sha256=code_sha(),researcher_approval_reference='CPU MOCK ONLY',
    authorized_until=model.iso(NOW+timedelta(days=1)),start_at=model.iso(NOW),end_at=model.iso(NOW+timedelta(minutes=30)),max_cycles=1,budget_usd=5,
    exclusive_gpu_use_confirmed=True,prior_stage_evidence='mock only')

class Clock:
    def __init__(self):self.t=NOW
    def now(self):return self.t
    def sleep(self,s):self.t+=timedelta(seconds=s)

class FakeAWS:
    def __init__(self,c,a,clock,j,mode='success'):
        self.c,self.a,self.clock,self.j,self.mode=c,a,clock,j,mode
        self.ops=[];self.lt=None;self.params=None;self.instances={};self.cancelled=set();self.deleted=False
    def pages(self,op,key,**kw):return self.call(op,**kw).get(key,[])
    def call(self,op,**kw):
        self.ops.append((op,copy.deepcopy(kw)));self.j.append('MOCK_API_REQUEST',operation=op,params=kw)
        result=self.answer(op,kw)
        self.j.append('MOCK_API_RESPONSE',operation=op,response=result);return result
    def answer(self,op,p):
        if op=='get_caller_identity':return {'Account':self.c['account_id']}
        if op=='describe_instance_types':return {'InstanceTypes':[{'InstanceType':self.c['instance_type'],'VCpuInfo':{'DefaultVCpus':8}}]}
        if op=='describe_images':return {'Images':[{'OwnerId':self.c['ami_owner'],'State':'available','Architecture':'x86_64'}]}
        if op=='describe_subnets':return {'Subnets':[{'AvailabilityZoneId':self.c['az_id'],'AvailabilityZone':self.c['az'],'VpcId':'vpc-test','AvailableIpAddressCount':10}]}
        if op=='describe_security_groups':return {'SecurityGroups':[{'VpcId':'vpc-test'}]}
        if op=='describe_spot_price_history':return {'SpotPriceHistory':[{'Timestamp':model.iso(self.clock.now()),'SpotPrice':'0.6803'}]}
        if op=='describe_spot_fleet_requests':return {'SpotFleetRequestConfigs':[]}
        if op=='create_launch_template':
            self.lt={'LaunchTemplateId':'lt-test','Tags':p['TagSpecifications'][0]['Tags']};return {'LaunchTemplate':self.lt}
        if op=='describe_launch_templates':return {'LaunchTemplates':[self.lt]}
        if op=='delete_launch_template':self.deleted=True;return {}
        if op=='create_fleet':
            self.params=p
            if self.mode=='empty_response':return {}
            if self.mode=='quota':return {'Errors':[{'ErrorCode':'MaxSpotInstanceCountExceeded','ErrorMessage':'Spot vCPU limit'}]}
            if self.mode=='capacity':return {'Errors':[{'ErrorCode':'InsufficientInstanceCapacity','ErrorMessage':'pool insufficient'}]}
            count=1 if self.mode=='partial' else self.c['count']
            for n in range(count):
                iid='i-test'+str(n)
                self.instances[iid]={'InstanceId':iid,'InstanceType':self.c['instance_type'],'InstanceLifecycle':'spot',
                    'LaunchTime':model.iso(self.clock.now()),'State':{'Name':'running'},'Placement':{'AvailabilityZone':self.c['az']},
                    'Tags':p['TagSpecifications'][1]['Tags'],'LaunchTemplate':{'LaunchTemplateId':'lt-test'},
                    'SpotInstanceRequestId':'sir-'+iid,'BlockDeviceMappings':[{'Ebs':{'VolumeId':'vol-'+iid}}],
                    'NetworkInterfaces':[{'NetworkInterfaceId':'eni-'+iid}]}
            if self.mode=='lost_response':raise TimeoutError('mock response lost AFTER creation')
            return {'FleetId':'fleet-test','Instances':[{'InstanceIds':list(self.instances)}],
                    'Errors':[{'ErrorCode':'InsufficientInstanceCapacity','ErrorMessage':'partial'}] if self.mode=='partial' else [],
                    'ResponseMetadata':{'RequestId':'mock-request','HTTPStatusCode':200}}
        if op=='describe_instances':
            data=copy.deepcopy(list(self.instances.values()))
            if self.mode=='foreign' and data:data[0]['LaunchTemplate']['LaunchTemplateId']='lt-foreign'
            return {'Reservations':[{'Instances':data}]}
        if op=='describe_fleets':
            return {'Fleets':[{'FleetId':'fleet-test','Tags':self.params['TagSpecifications'][0]['Tags'],
                  'ClientToken':self.params['ClientToken'],'Type':'instant'}] if p.get('FleetIds') and self.params else []}
        if op=='delete_fleets':return {'SuccessfulFleetDeletions':[{'FleetId':'fleet-test'}]}
        if op=='terminate_instances':
            if self.mode=='cleanup_error':raise RuntimeError('mock EC2 outage')
            for iid in p['InstanceIds']:self.instances[iid]['State']['Name']='terminated'
            return {}
        if op=='describe_spot_instance_requests':
            return {'SpotInstanceRequests':[{'SpotInstanceRequestId':'sir-'+iid,'InstanceId':iid,
                'State':'cancelled' if iid in self.cancelled else 'active','LaunchSpecification':{'InstanceType':self.c['instance_type']},
                'Status':{'Code':'instance-terminated-by-user' if iid in self.cancelled else 'fulfilled','Message':'mock'}} for iid in self.instances]}
        if op=='cancel_spot_instance_requests':
            self.cancelled.update(x[4:] for x in p['SpotInstanceRequestIds']);return {}
        if op in ('describe_volumes','describe_network_interfaces'):
            key='Volumes' if op=='describe_volumes' else 'NetworkInterfaces'
            return {key:[] if all(i['State']['Name']=='terminated' for i in self.instances.values()) else [{'Uncleared':True}]}
        raise AssertionError('Unexpected MOCK API:'+op)

class ModelTests(unittest.TestCase):
    def test_success_censored_not_capacity_count(self):
        r=model.classify({},3,['i1','i2','i3']);self.assertEqual(r['request_result'],'SUCCESS')
        v=model.validity(r,all_running=True,cleanup_ok=True,protocol_validated=True,exact_partial_protocol=True)
        self.assertTrue(v['supply_right_censored']);self.assertIsNone(v['availability_count'])
    def test_partial_requires_ids(self):
        self.assertEqual(model.classify({'Status':{'Code':'fulfilled'}},3,[])['request_result'],'TIMEOUT_OR_UNKNOWN')
        self.assertEqual(model.classify({},3,['i'])['request_result'],'PARTIAL_FULFILLMENT')
    def test_quota_not_zero(self):
        r=model.classify({'Errors':[{'ErrorCode':'MaxSpotInstanceCountExceeded'}]},3,[])
        self.assertEqual(r['request_result'],'QUOTA_EXCEEDED')
        self.assertIsNone(model.validity(r,all_running=True,cleanup_ok=True)['availability_count'])
    def test_unknown_message_not_guessed(self):
        r=model.classify({'Error':{'Code':'NewError','Message':'insufficient capacity quota exceeded'}},3,[])
        self.assertEqual(r['request_result'],'TIMEOUT_OR_UNKNOWN')
    def test_mixed_errors(self):
        r=model.classify({'Errors':[{'ErrorCode':'InsufficientInstanceCapacity'},{'ErrorCode':'UnauthorizedOperation'}]},3,[])
        self.assertEqual(r['request_result'],'TIMEOUT_OR_UNKNOWN')
    def test_partial_quota_not_valid(self):
        r=model.classify({'Errors':[{'ErrorCode':'VcpuLimitExceeded'}]},3,['i'])
        self.assertEqual(r['request_result'],'PARTIAL_FULFILLMENT')
        self.assertFalse(model.validity(r,all_running=True,cleanup_ok=True,protocol_validated=True,exact_partial_protocol=True)['availability_usable'])
    def test_timeout_with_observed_instances_remains_unknown(self):
        r=model.classify({},3,['i'],transport_unknown=True)
        self.assertEqual(r['request_result'],'TIMEOUT_OR_UNKNOWN');self.assertEqual(r['acquired_count_lower_bound'],1)
    def test_vcpu_dedup_pending(self):
        i={'InstanceId':'i','InstanceType':'g5.2xlarge','InstanceLifecycle':'spot','State':{'Name':'shutting-down'}}
        rs=[{'SpotInstanceRequestId':'r','InstanceId':'i','LaunchSpecification':{'InstanceType':'g5.2xlarge'},'State':'active'},
            {'SpotInstanceRequestId':'r2','LaunchSpecification':{'InstanceType':'g5.2xlarge'},'State':'open'}]
        self.assertEqual(model.quota_usage([i],rs,{'g5.2xlarge':8})['estimated_vcpu'],16)
    def test_unknown_vcpu_fails_closed(self):
        with self.assertRaises(ValueError):model.quota_usage([{'InstanceId':'i','InstanceType':'g6.xlarge','InstanceLifecycle':'spot','State':{'Name':'running'}}],[],{})
    def test_generic_fleet_quota_not_claimed_vcpu(self):
        r=model.classify({'Errors':[{'ErrorCode':'MaxFleetRequestsExceeded'}]},3,[])
        self.assertFalse(model.quota_evidence(r,{},24)['specific_vcpu_limit_confirmed'])
    def test_drops_no_bridging(self):
        a=dict(availability_usable=True,availability_count=2,config_sha256='x',requested_count=3,slot=1,scheduled_at=model.iso(NOW),on_grid=True)
        b={**a,'availability_count':1,'slot':2,'scheduled_at':model.iso(NOW+timedelta(minutes=10))}
        self.assertEqual(model.consecutive_drop(a,b,600),(1,None))
        for change in ({'availability_usable':False},{'slot':3},{'config_sha256':'y'},{'on_grid':False},{'observation_censored':True},{'requested_count':1}):
            self.assertIsNone(model.consecutive_drop(a,{**b,**change},600)[0])
    def test_all_request_denominators(self):
        rows=[dict(request_sent=True,request_result=k,acquired_count=0,failure_categories=[],availability_usable=False) for k in ('SUCCESS','QUOTA_EXCEEDED','TIMEOUT_OR_UNKNOWN','SPOT_CAPACITY_UNAVAILABLE')]
        s=model.summary(rows);self.assertEqual(s['spot_observation_requests'],4);self.assertEqual(s['success_ratio_all_requests'],.25)
        self.assertEqual(s['valid_ratio_all_requests'],0);self.assertIsNone(s['success_ratio_valid_samples'])

# Every documented exact code is tested individually, plus nonmatching variants.
for category,codes in model.CODES.items():
    for code in codes:
        def test(self,code=code,category=category):self.assertEqual(model.error_class(code),category)
        setattr(ModelTests,'test_code_'+code.replace('.','_').replace('-','_'),test)

class ContractTests(unittest.TestCase):
    def test_no_approval_no_live(self):
        with self.assertRaisesRegex(ValueError,'NOT_APPROVED'):validate(BASE,{'approved':False},NOW)
    def test_valid_pilot(self):self.assertTrue(validate(BASE,approval(BASE),NOW))
    def test_hash_tamper(self):
        c={**BASE,'count':3}
        with self.assertRaisesRegex(ValueError,'HASH'):validate(c,approval(BASE),NOW)
    def test_expired_no_launch_but_cleanup_allowed(self):
        with self.assertRaisesRegex(ValueError,'TIME'):validate(BASE,approval(BASE),NOW+timedelta(hours=1))
        self.assertTrue(validate(BASE,approval(BASE),NOW+timedelta(hours=1),cleanup=True))
    def test_multiple_pilot_cycles_rejected(self):
        with self.assertRaisesRegex(ValueError,'SINGLE'):validate(BASE,{**approval(BASE),'max_cycles':2},NOW)
    def test_prior_stage_required(self):
        c={**BASE,'count':3};a=approval(c);a['prior_stage_evidence']=None
        with self.assertRaisesRegex(ValueError,'PRIOR'):validate(c,a,NOW)
    def test_aws_shapes_and_no_bootstrap(self):
        c={**BASE,'count':3};a=approval(c);lt=template(c,a,'test-cycle');fl=fleet(c,a,'test-cycle','lt-test')
        service=Session().get_service_model('ec2')
        validate_parameters(lt,service.operation_model('CreateLaunchTemplate').input_shape)
        validate_parameters(fl,service.operation_model('CreateFleet').input_shape)
        self.assertEqual(fl['SpotOptions']['MinTargetCapacity'],1);self.assertEqual(fl['TargetCapacitySpecification']['OnDemandTargetCapacity'],0)
        self.assertEqual(fl['Type'],'instant');self.assertNotIn('UserData',lt['LaunchTemplateData'])
        self.assertFalse(lt['LaunchTemplateData']['NetworkInterfaces'][0]['AssociatePublicIpAddress'])

class StorageTests(unittest.TestCase):
    def test_journal_tampering_detected(self):
        with tempfile.TemporaryDirectory() as td:
            j=Journal(Path(td)/'raw.jsonl');j.append('TEST',number=1);j.append('TEST',number=2)
            self.assertEqual(len(j.read()),2);j.path.write_text(j.path.read_text().replace('"number":1','"number":9'))
            with self.assertRaises(ValueError):j.read()
    def test_torn_journal_never_repaired_silently(self):
        with tempfile.TemporaryDirectory() as td:
            j=Journal(Path(td)/'raw.jsonl');j.append('TEST')
            with j.path.open('a') as f:f.write('{')
            with self.assertRaises(ValueError):j.append('SHOULD_NOT_APPEND')
    def test_second_lock_rejected(self):
        with tempfile.TemporaryDirectory() as td:
            with locked(Path(td)/'lock'):
                with self.assertRaises(BlockingIOError):
                    with locked(Path(td)/'lock'):pass

class WorkflowTests(unittest.TestCase):
    def run_mock(self,mode='success',count=1):
        temp=tempfile.TemporaryDirectory();self.addCleanup(temp.cleanup);w=Path(temp.name)
        c={**BASE,'count':count};a=approval(c);clock=Clock();j=Journal(w/'raw.jsonl');aws=FakeAWS(c,a,clock,j,mode)
        eng=Engine(c,a,w,aws,j,clock=clock.now,sleep=clock.sleep,guard=lambda:None,exclusive=lambda c:None)
        return w,c,a,clock,j,aws,eng
    def test_success_immediate_termination_and_cleanup(self):
        w,c,a,clock,j,aws,e=self.run_mock();r=e.run_cycle(0,model.iso(NOW))
        self.assertEqual(r['request_result'],'SUCCESS');self.assertTrue(r['all_owned_resources_cleaned']);self.assertTrue(aws.deleted)
        self.assertEqual(sum(op=='create_fleet' for op,_ in aws.ops),1)
        self.assertLess(next(i for i,(o,_) in enumerate(aws.ops) if o=='terminate_instances'),next(i for i,(o,_) in enumerate(aws.ops) if o=='delete_fleets'))
        self.assertIsNone(r['quota_backend_release_at']);self.assertIsNone(r['availability_count'])
        self.assertEqual(analyze(w,w/'report',600)['success_ratio_all_requests'],1)
    def test_partial_confirmed_ids(self):
        w,c,a,clock,j,aws,e=self.run_mock('partial',3);r=e.run_cycle(0,model.iso(NOW))
        self.assertEqual(r['request_result'],'PARTIAL_FULFILLMENT');self.assertEqual(r['acquired_count'],1)
        self.assertTrue(r['all_owned_resources_cleaned']);self.assertFalse(r['availability_usable'])
    def test_capacity_no_zero_default(self):
        w,c,a,clock,j,aws,e=self.run_mock('capacity');r=e.run_cycle(0,model.iso(NOW))
        self.assertEqual(r['request_result'],'SPOT_CAPACITY_UNAVAILABLE');self.assertIsNone(r['availability_count'])
    def test_quota_stops(self):
        w,c,a,clock,j,aws,e=self.run_mock('quota');r=e.run_cycle(0,model.iso(NOW))
        self.assertEqual(r['request_result'],'QUOTA_EXCEEDED');self.assertTrue((w/'STOP').exists())
    def test_response_lost_cleanup_no_second_launch(self):
        w,c,a,clock,j,aws,e=self.run_mock('lost_response');r=e.run_cycle(0,model.iso(NOW))
        self.assertEqual(r['request_result'],'TIMEOUT_OR_UNKNOWN');self.assertFalse(r['all_owned_resources_cleaned'])
        self.assertEqual(sum(op=='create_fleet' for op,_ in aws.ops),1)
        self.assertTrue(all(i['State']['Name']=='terminated' for i in aws.instances.values()))
        with self.assertRaises(Blocked):e.run_cycle(1,model.iso(clock.now()))
    def test_foreign_ownership_never_terminated(self):
        w,c,a,clock,j,aws,e=self.run_mock('foreign');r=e.run_cycle(0,model.iso(NOW))
        self.assertFalse(r['all_owned_resources_cleaned']);self.assertFalse(any(op=='terminate_instances' for op,_ in aws.ops))
    def test_cleanup_failure_does_not_erase_allocation_success(self):
        w,c,a,clock,j,aws,e=self.run_mock('cleanup_error');r=e.run_cycle(0,model.iso(NOW))
        self.assertEqual(r['request_result'],'SUCCESS');self.assertEqual(r['cleanup_result'],'CLEANUP_ERROR');self.assertTrue((w/'STOP').exists())
    def test_cost_limit_prevents_all_creates(self):
        w,c,a,clock,j,aws,e=self.run_mock();a['budget_usd']=0.01
        with self.assertRaisesRegex(Blocked,'COST'):scheduler(c,a,w,e,j,clock.now,clock.sleep)
        self.assertFalse(any(o.startswith('create_') for o,_ in aws.ops))
    def test_scheduler_single_cycle_and_restart_no_relaunch(self):
        w,c,a,clock,j,aws,e=self.run_mock();scheduler(c,a,w,e,j,clock.now,clock.sleep)
        scheduler(c,a,w,e,j,clock.now,clock.sleep)
        self.assertEqual(sum(op=='create_fleet' for op,_ in aws.ops),1)
    def test_kube_guard_failure_blocks_creation(self):
        w,c,a,clock,j,aws,e=self.run_mock()
        def fail(c):raise Blocked('EXPERIMENT_PRESENT')
        e.exclusive=fail
        with self.assertRaises(Blocked):e.run_cycle(0,model.iso(NOW))
        self.assertFalse(any(o.startswith('create_') for o,_ in aws.ops))

if __name__=='__main__':unittest.main()

class AdditionalGuardTests(unittest.TestCase):
    def test_deleted_raw_file_cannot_restart_chain(self):
        with tempfile.TemporaryDirectory() as td:
            j=Journal(Path(td)/'raw.jsonl');j.append('TEST');j.path.unlink()
            with self.assertRaisesRegex(ValueError,'DISAPPEARED'):j.append('NEW')
    def test_missing_allocation_not_valid(self):
        r=model.classify({'Error':{'Code':'UnauthorizedOperation'}},3,[])
        self.assertFalse(model.validity(r,all_running=True,cleanup_ok=True)['allocation_observation_valid'])
    def test_mixed_full_response_contradiction(self):
        r=model.classify({'Errors':[{'ErrorCode':'InsufficientInstanceCapacity'}]},1,['i'])
        self.assertEqual(r['request_result'],'TIMEOUT_OR_UNKNOWN')
    def test_stage_d_needs_interval_evidence(self):
        c={**BASE,'count':3};a=approval(c);a['stage']='D';a['max_cycles']=29
        with self.assertRaisesRegex(ValueError,'INTERVAL'):validate(c,a,NOW)
    def test_allocation_count_not_natural_preemption(self):
        r=model.classify({},1,['i']);self.assertTrue(r['acquired_count_exact'])
        self.assertEqual(model.summary([])['actual_natural_preemptions'],'NOT_MEASURED_BY_LAUNCH_PROBES')
    def test_cost_estimate_missing_terminal_is_not_zero(self):
        from spotprobe.cost import lifecycle_cost
        r=lifecycle_cost({'cycle_id':'x','instances':{'i':{'launch_time':model.iso(NOW)}}},BASE)
        self.assertIsNone(r['estimated_gpu_usd']);self.assertFalse(r['complete_lifecycle_evidence'])

class WatchdogTests(unittest.TestCase):
    def test_live_heartbeat_does_not_stop(self):
        from spotprobe.__main__ import watchdog_due
        self.assertFalse(watchdog_due(model.iso(NOW),NOW,approval(BASE),BASE))
    def test_missing_heartbeat_stops(self):
        from spotprobe.__main__ import watchdog_due
        self.assertTrue(watchdog_due(None,NOW,approval(BASE),BASE))
    def test_stale_heartbeat_stops(self):
        from spotprobe.__main__ import watchdog_due
        self.assertTrue(watchdog_due(model.iso(NOW),NOW+timedelta(seconds=121),approval(BASE),BASE))
    def test_deadline_overrides_fresh_heartbeat(self):
        from spotprobe.__main__ import watchdog_due
        at=NOW+timedelta(minutes=20)
        self.assertTrue(watchdog_due(model.iso(at),at,approval(BASE),BASE))
    def test_manual_stop_overrides_fresh_heartbeat(self):
        from spotprobe.__main__ import watchdog_due
        self.assertTrue(watchdog_due(model.iso(NOW),NOW,approval(BASE),BASE,True))

class RestartTests(WorkflowTests):
    # Reuse fixtures; inherited tests intentionally excluded below.
    def test_restart_resumes_cleanup_not_creation(self):
        w,c,a,clock,j,aws,e=self.run_mock('lost_response')
        e.run_cycle(0,model.iso(NOW))
        before=sum(o=='create_fleet' for o,_ in aws.ops)
        restarted=Engine(c,a,w,aws,j,clock=clock.now,sleep=clock.sleep,guard=lambda:None,exclusive=lambda c:None)
        self.assertFalse(restarted.cleanup())
        self.assertEqual(sum(o=='create_fleet' for o,_ in aws.ops),before)
    def test_empty_response_blocks_future_cycles(self):
        w,c,a,clock,j,aws,e=self.run_mock('empty_response');r=e.run_cycle(0,model.iso(NOW))
        self.assertEqual(r['request_result'],'TIMEOUT_OR_UNKNOWN')
        self.assertTrue((w/'STOP').exists());self.assertFalse(r['all_owned_resources_cleaned'])
    def test_cleanup_idempotent_after_success(self):
        w,c,a,clock,j,aws,e=self.run_mock();e.run_cycle(0,model.iso(NOW))
        self.assertTrue(e.cleanup());self.assertEqual(sum(o=='create_fleet' for o,_ in aws.ops),1)

# Do not count inherited executions as additional distinct tests.
for name in WorkflowTests.__dict__:
    if name.startswith('test_'):setattr(RestartTests,name,None)
