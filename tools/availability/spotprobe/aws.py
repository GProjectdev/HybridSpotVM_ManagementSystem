"""Live SDK adapter; constructing it requires explicit authorization at the caller.
No automatic retries of mutation APIs. Raw parsed SDK responses/errors are retained.
"""
import time
import boto3
from botocore.config import Config
from botocore.exceptions import ClientError
from .storage import safe_json
from .model import utcnow,iso

class APIError(Exception):
 def __init__(self,response):self.response=response;super().__init__(response.get('Error',{}).get('Code','UNKNOWN'))

class AWS:
 def __init__(self,profile,region,journal,heartbeat=lambda:None):
  session=boto3.Session(profile_name=profile,region_name=region)
  opts=Config(connect_timeout=8,read_timeout=30,retries={'total_max_attempts':1},user_agent_extra='seoul-spot-probe-stage-A')
  self.ec2=session.client('ec2',config=opts);self.sts=session.client('sts',config=opts)
  self.journal=journal;self.heartbeat=heartbeat
 def call(self,op,**params):
  client=self.sts if op=='get_caller_identity' else self.ec2
  self.heartbeat();started=iso(utcnow());t=time.monotonic()
  self.journal.append('API_REQUEST',operation=op,started_at=started,params=params)
  try:
   response=getattr(client,op)(**params)
  except ClientError as e:
   self.journal.append('API_ERROR',operation=op,started_at=started,received_at=iso(utcnow()),elapsed_seconds=time.monotonic()-t,response=e.response)
   raise APIError(e.response) from e
  except Exception as e:
   self.journal.append('API_TRANSPORT_UNKNOWN',operation=op,started_at=started,received_at=iso(utcnow()),elapsed_seconds=time.monotonic()-t,error_type=type(e).__name__,message=str(e))
   raise
  self.journal.append('API_RESPONSE',operation=op,started_at=started,received_at=iso(utcnow()),elapsed_seconds=time.monotonic()-t,response=response)
  return safe_json(response)
 def pages(self,op,key,**params):
  out=[];tokens=set()
  while True:
   r=self.call(op,**params);out.extend(r.get(key,[]));token=r.get('NextToken')
   if not token:return out
   if token in tokens:raise ValueError('REPEATED_PAGINATION_TOKEN')
   tokens.add(token);params['NextToken']=token
