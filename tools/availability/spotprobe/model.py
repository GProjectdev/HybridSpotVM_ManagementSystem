"""Pure measurement rules. Error messages are evidence, never substring heuristics."""
import hashlib
import json
import math
import re
from collections import Counter
from datetime import datetime, timezone, timedelta

CLASSES = ('SUCCESS', 'PARTIAL_FULFILLMENT', 'SPOT_CAPACITY_UNAVAILABLE',
           'QUOTA_EXCEEDED', 'PERMISSION_ERROR', 'CONFIGURATION_ERROR',
           'PRICE_CONSTRAINT', 'TIMEOUT_OR_UNKNOWN', 'CLEANUP_ERROR')
CODES = {
 'SPOT_CAPACITY_UNAVAILABLE': {'InsufficientInstanceCapacity', 'InsufficientCapacity', 'capacity-not-available'},
 'QUOTA_EXCEEDED': {'MaxSpotInstanceCountExceeded', 'VcpuLimitExceeded', 'InstanceLimitExceeded', 'MaxSpotFleetRequestCountExceeded', 'MaxFleetRequestsExceeded', 'MaxSpotFleetRequestCapacityExceeded', 'limit-exceeded'},
 'PERMISSION_ERROR': {'UnauthorizedOperation', 'AuthFailure', 'AccessDenied', 'AccessDeniedException', 'OptInRequired', 'InvalidClientTokenId', 'ExpiredToken', 'ExpiredTokenException'},
 'CONFIGURATION_ERROR': {'InvalidAMIID.NotFound', 'InvalidAMIID.Malformed', 'InvalidSubnetID.NotFound', 'InvalidGroup.NotFound', 'InvalidParameter', 'InvalidParameterValue', 'InvalidParameterCombination', 'InvalidLaunchTemplateId.NotFound', 'InvalidLaunchTemplateName.NotFoundException', 'InvalidKMSKey.InvalidState', 'Unsupported', 'bad-parameters', 'constraint-not-fulfillable', 'az-group-constraint'},
 'PRICE_CONSTRAINT': {'SpotMaxPriceTooLow', 'MaxSpotPriceTooLow', 'price-too-low'},
}

def utcnow(): return datetime.now(timezone.utc)
def iso(t): return t.astimezone(timezone.utc).isoformat()
def instant(s):
 t = datetime.fromisoformat(s.replace('Z', '+00:00'))
 if t.tzinfo is None: raise ValueError('timezone required')
 return t.astimezone(timezone.utc)
def canonical(obj): return json.dumps(obj, sort_keys=True, separators=(',', ':'), ensure_ascii=False, allow_nan=False).encode()
def digest(obj): return hashlib.sha256(canonical(obj)).hexdigest()
def error_class(code):
 return next((k for k,v in CODES.items() if code in v), 'TIMEOUT_OR_UNKNOWN')

def classify(response, requested, observed_ids, *, transport_unknown=False):
 """Partial fulfillment requires actual identified instances, not a status string."""
 if type(requested) is not int or not 1 <= requested <= 3: raise ValueError('bad target')
 response = response or {}
 errors = list(response.get('Errors', []))
 if response.get('Error'): errors.append(response['Error'])
 reasons = sorted({error_class(e.get('ErrorCode', e.get('Code', ''))) for e in errors})
 n = len(set(observed_ids))
 if transport_unknown or n > requested:
  result = 'TIMEOUT_OR_UNKNOWN'
 elif n == requested and not errors: result = 'SUCCESS'
 elif 0 < n < requested: result = 'PARTIAL_FULFILLMENT'
 elif n == requested: result = 'TIMEOUT_OR_UNKNOWN'  # contradictory evidence
 elif len(reasons) == 1: result = reasons[0]
 else: result = 'TIMEOUT_OR_UNKNOWN'
 return {'request_result':result, 'failure_categories':reasons, 'api_errors':errors,
         'api_error_codes':[e.get('ErrorCode',e.get('Code')) for e in errors],
         'api_error_messages':[e.get('ErrorMessage',e.get('Message')) for e in errors],
         'requested_count':requested, 'acquired_count':n,
         'acquired_count_lower_bound':n, 'acquired_count_exact':not transport_unknown and n<=requested, 'full_fulfillment':n == requested,
         'acquired_ids':sorted(set(observed_ids)), 'response_ambiguous':transport_unknown}

def validity(result, *, all_running, cleanup_ok, protocol_validated=False,
             exact_partial_protocol=False):
 """Strict primary analysis: unknown/censored samples never become zero.

 Full k is an exact allocation count but a right-censored supply observation.
 Default protocol is unvalidated; even an API success does not authorize Desai input.
 Optional partial protocol must be approved after Stage C, never inferred here.
 """
 n,k = result['acquired_count'],result['requested_count']
 reasons=[]
 censored = n >= k or result['request_result'] not in ('PARTIAL_FULFILLMENT','SPOT_CAPACITY_UNAVAILABLE')
 pure_capacity = result['failure_categories'] == ['SPOT_CAPACITY_UNAVAILABLE']
 if not protocol_validated: reasons.append('PILOT_OBSERVATION_DEFINITION_UNVALIDATED')
 if censored: reasons.append('CENSORED_OR_UNKNOWN_SUPPLY')
 if not exact_partial_protocol: reasons.append('PARTIAL_QUANTITY_SEMANTICS_UNVALIDATED')
 if not pure_capacity: reasons.append('NOT_EXCLUSIVELY_EXPLICIT_CAPACITY_LIMIT')
 if n and not all_running: reasons.append('RUNNING_NOT_CONFIRMED_FOR_ALL')
 if not cleanup_ok: reasons.append('CLEANUP_UNVERIFIED')
 # Explicit capacity failure is local to this exact instant request, never AWS-wide zero.
 usable = not reasons
 return {'supply_right_censored':n == k, 'observation_censored':censored,
         'availability_usable':usable, 'availability_count':n if usable else None,
         'exclusion_reasons':reasons,
         'allocation_observation_valid':result['request_result'] in ('SUCCESS','PARTIAL_FULFILLMENT') and not result['response_ambiguous'] and all_running,
         'availability_definition':'strict-single-pool-instant-probe-count-not-natural-preemption'}

def quota_usage(instances, requests, vcpus):
 """Regional G/VT quota. A fulfilled request and its instance count once."""
 def is_gvt(t): return bool(re.fullmatch(r'(g\d[^.]*|vt\d[^.]*)\..+', t or ''))
 counted=set();used=0;details=[]
 for i in instances:
  typ=i.get('InstanceType','');state=i['State']['Name']
  if i.get('InstanceLifecycle')!='spot' or not is_gvt(typ) or state=='terminated':continue
  # stopped/pending/shutting-down remain conservative reservations until proven cleared.
  if typ not in vcpus:raise ValueError('UNKNOWN_VCPU:'+typ)
  counted.add(i['InstanceId']);used+=vcpus[typ]
  details.append({'instance_id':i['InstanceId'],'state':state,'vcpu':vcpus[typ]})
 for r in requests:
  if r.get('State') in ('closed','cancelled','failed'):continue
  typ=r.get('LaunchSpecification',{}).get('InstanceType','')
  if not is_gvt(typ):continue
  if r.get('InstanceId') in counted:continue
  if typ not in vcpus:raise ValueError('UNKNOWN_VCPU:'+typ)
  used+=vcpus[typ];details.append({'request_id':r['SpotInstanceRequestId'],'state':r['State'],'vcpu':vcpus[typ]})
 return {'estimated_vcpu':used,'details':details,'quota_vcpu':32,'quota_source':'researcher-confirmed-not-API','backend_release_observed':False}

def consecutive_drop(a,b,interval):
 if not a.get('availability_usable') or not b.get('availability_usable'):return None,'INVALID_OR_CENSORED_ENDPOINT'
 if any(x.get('observation_censored') or x.get('supply_right_censored') for x in (a,b)):return None,'CENSORED_ENDPOINT'
 if a['config_sha256']!=b['config_sha256'] or a['requested_count']!=b['requested_count']:return None,'CONTRACT_CHANGE'
 if b['slot']!=a['slot']+1:return None,'MISSING_SLOT'
 if (instant(b['scheduled_at'])-instant(a['scheduled_at'])).total_seconds()!=interval:return None,'IRREGULAR_GRID'
 if not all(x.get('on_grid',False) for x in (a,b)):return None,'LATE_OBSERVATION'
 return max(0,a['availability_count']-b['availability_count']),None

def summary(rows):
 requested=[r for r in rows if r.get('request_sent')]
 counts=Counter(r['request_result'] for r in requested)
 exclusions=Counter(x for r in rows for x in r.get('exclusion_reasons',[]))
 valid=[r for r in requested if r.get('availability_usable')]
 def rate(n,d):return n/d if d else None
 n=len(requested)
 return {'cycles':len(rows),'spot_observation_requests':n,'preflight_blocked_cycles':sum(not r.get('request_sent') and r.get('kind')!='MISSED_SLOT' for r in rows),
         'missed_slots':sum(r.get('kind')=='MISSED_SLOT' for r in rows),
         'request_result_counts':{k:counts[k] for k in CLASSES if k!='CLEANUP_ERROR'},
         'cleanup_error_cycles':sum(r.get('cleanup_result')=='CLEANUP_ERROR' for r in rows),
         'success_ratio_all_requests':rate(counts['SUCCESS'],n),
         'capacity_only_failure_ratio_all_requests':rate(counts['SPOT_CAPACITY_UNAVAILABLE'],n),
         'requests_with_explicit_capacity_error':sum('SPOT_CAPACITY_UNAVAILABLE' in r.get('failure_categories',[]) for r in requested),
         'requests_with_error_category':{k:sum(k in r.get('failure_categories',[]) for r in requested) for k in CODES},
         'iam_configuration_price_failure_requests':sum(r['request_result'] in ('PERMISSION_ERROR','CONFIGURATION_ERROR','PRICE_CONSTRAINT') for r in requested),
         'valid_samples':len(valid),'valid_ratio_all_requests':rate(len(valid),n),
         'success_ratio_valid_samples':rate(sum(r['request_result']=='SUCCESS' for r in valid),len(valid)),
         'valid_result_counts':dict(Counter(r['request_result'] for r in valid)),
         'partial_acquired_counts':[r['acquired_count'] for r in requested if r['request_result']=='PARTIAL_FULFILLMENT'],
         'exclusion_counts':dict(exclusions),'denominator_warning':'valid subset is selected, not unbiased overall availability',
         'actual_natural_preemptions':'NOT_MEASURED_BY_LAUNCH_PROBES'}

def quota_evidence(result, usage, requested_vcpu):
 """Fleet/request-count limits must not be mislabeled as the 32-vCPU limit."""
 codes=[e.get('ErrorCode',e.get('Code','')) for e in result['api_errors']]
 return {'requested_vcpu':requested_vcpu, 'observed_usage':usage,
         'quota_vcpu':32,'quota_source':'researcher-confirmed-not-ServiceQuotas-API',
         'quota_category_confirmed':'QUOTA_EXCEEDED' in result['failure_categories'],
         'specific_vcpu_limit_confirmed':any(c == 'VcpuLimitExceeded' for c in codes),
         'quota_dimension_note':'Generic fleet/request/limit-exceeded codes do not prove the 32-vCPU limit caused failure.'}
