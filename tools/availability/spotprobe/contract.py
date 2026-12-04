"""Fail-closed paid-run contract and immutable AWS request construction."""
import hashlib
import re
from pathlib import Path
from .model import digest, instant

ROOT = Path(__file__).resolve().parent.parent

def code_sha():
    return digest({str(p.relative_to(ROOT)): hashlib.sha256(p.read_bytes()).hexdigest()
                   for p in sorted((ROOT/'spotprobe').glob('*.py'))})

def validate(config, approval, now, *, cleanup=False):
    if approval.get('approved') is not True: raise ValueError('PAID_EXECUTION_NOT_APPROVED')
    if approval.get('config_sha256') != digest(config): raise ValueError('CONFIG_HASH_MISMATCH')
    if approval.get('code_sha256') != code_sha(): raise ValueError('CODE_HASH_MISMATCH')
    if not re.fullmatch('[a-z0-9-]{8,48}', approval.get('collection_id','')): raise ValueError('COLLECTION_ID')
    if not approval.get('researcher_approval_reference'): raise ValueError('MISSING_APPROVAL_RECORD')
    stage=approval.get('stage')
    if stage not in ('B','C','D','E'): raise ValueError('INVALID_STAGE')
    n=config.get('count')
    if type(n) is not int or n != (1 if stage=='B' else 3): raise ValueError('STAGE_COUNT_MISMATCH')
    if stage in ('B','C') and approval.get('max_cycles') != 1: raise ValueError('PILOT_SINGLE_CYCLE_ONLY')
    if stage in ('C','D','E') and not approval.get('prior_stage_evidence'): raise ValueError('PRIOR_STAGE_UNVERIFIED')
    if not approval.get('exclusive_gpu_use_confirmed'): raise ValueError('E1_E2_EXCLUSION_UNCONFIRMED')
    if config.get('region')!='ap-northeast-2' or config.get('az')!='ap-northeast-2c' or config.get('az_id')!='apne2-az3': raise ValueError('POOL_MISMATCH')
    if config.get('instance_type')!='g5.2xlarge' or config.get('vcpu')!=8 or config.get('quota_vcpu')!=32: raise ValueError('TYPE_OR_QUOTA_MISMATCH')
    if config.get('interval_seconds') not in (600,900,1200,1800): raise ValueError('UNAPPROVED_INTERVAL')
    if stage in ('D','E') and not approval.get('pilot_interval_evidence'): raise ValueError('INTERVAL_NOT_VALIDATED')
    start,end=instant(approval['start_at']),instant(approval['end_at'])
    if end <= start or end > instant(approval['authorized_until']): raise ValueError('ABSOLUTE_DEADLINE')
    duration=(end-start).total_seconds()
    if stage in ('B','C') and duration>1800: raise ValueError('PILOT_MAX_30_MINUTES')
    if stage=='D' and duration>18000: raise ValueError('STAGE_D_MAX_5_HOURS')
    reserve=config['cleanup_reserve_seconds']
    if reserve<600 or config['running_timeout_seconds']>600 or config['running_timeout_seconds']<30: raise ValueError('TIME_GUARDS')
    if approval.get('max_cycles',0)<1 or approval.get('budget_usd',0)<=0: raise ValueError('LIMITS')
    if config['cost_ceiling_per_instance_hour']<config['price_limit_usd_hour']+0.01: raise ValueError('COST_BOUND_TOO_LOW')
    # One complete cycle must fit even if no instance ever reaches running.
    if not cleanup and (now < start or (end-now).total_seconds() < reserve+config['running_timeout_seconds']+120): raise ValueError('NO_COMPLETE_CYCLE_TIME')
    return True

def tags(config, approval, cycle):
    return [{'Key':k,'Value':v} for k,v in {
        'Project':'seoul-g5-availability-probe','CollectionId':approval['collection_id'],
        'CycleId':cycle,'ConfigSHA256':digest(config)}.items()]

def template(config, approval, cycle):
    return {'LaunchTemplateName':cycle, 'ClientToken':cycle+'-lt',
      'TagSpecifications':[{'ResourceType':'launch-template','Tags':tags(config,approval,cycle)}],
      'LaunchTemplateData':{
       'ImageId':config['ami'], 'InstanceType':config['instance_type'],
       'NetworkInterfaces':[{'DeviceIndex':0,'SubnetId':config['subnet'],
          'Groups':[config['security_group']],'AssociatePublicIpAddress':False,
          'DeleteOnTermination':True}],
       'BlockDeviceMappings':[{'DeviceName':'/dev/xvda','Ebs':{
          'VolumeSize':8,'VolumeType':'gp3','DeleteOnTermination':True}}],
       'MetadataOptions':{'HttpTokens':'required','HttpEndpoint':'enabled'},
       'InstanceInitiatedShutdownBehavior':'terminate'}}

def fleet(config, approval, cycle, template_id):
    # No maintenance fleet, fallback, maximum-price bid or alternative pool.
    return {'Type':'instant','ClientToken':cycle+'-fleet',
       'LaunchTemplateConfigs':[{'LaunchTemplateSpecification':{'LaunchTemplateId':template_id,'Version':'1'},
           'Overrides':[{'InstanceType':config['instance_type'],'AvailabilityZone':config['az']}]}],
       'TargetCapacitySpecification':{'TotalTargetCapacity':config['count'],
           'SpotTargetCapacity':config['count'],'OnDemandTargetCapacity':0,'DefaultTargetCapacityType':'spot'},
       'SpotOptions':{'AllocationStrategy':'capacity-optimized','InstanceInterruptionBehavior':'terminate',
           'SingleInstanceType':True,'SingleAvailabilityZone':True,'MinTargetCapacity':1},
       'TagSpecifications':[{'ResourceType':r,'Tags':tags(config,approval,cycle)}
                            for r in ('fleet','instance','volume','network-interface')]}

def owned(obj, config, approval, cycle):
    actual={t['Key']:t['Value'] for t in obj.get('Tags',obj.get('TagSet',[]))}
    return all(actual.get(t['Key'])==t['Value'] for t in tags(config,approval,cycle))
