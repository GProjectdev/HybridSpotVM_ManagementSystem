import json
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch
from datetime import datetime,timedelta,timezone
from service import Store, inspect_data, target
from spotprobe.storage import atomic,Journal
from spotprobe.model import digest,iso

class ServiceTests(unittest.TestCase):
 def setUp(self):
  self.tmp=tempfile.TemporaryDirectory();self.addCleanup(self.tmp.cleanup);self.root=Path(self.tmp.name)
  self.c={'region':'ap-northeast-2','az':'ap-northeast-2c','instance_type':'g5.2xlarge','interval_seconds':900}
  self.a={'approved':False,'collection_id':'unapproved-test'}
  atomic(self.root/'config.json',self.c);atomic(self.root/'approval.json',self.a)
  self.store=Store({'stateDir':str(self.root/'state'),'datasets':{'seoul':{'configFile':str(self.root/'config.json'),'approvalFile':str(self.root/'approval.json')}}})
  self.body={'datasetKey':'seoul','target':target(self.c),'minSamples':3,'minHistorySeconds':1800,'requestUID':'user1','generation':1}
 def submit(self):return self.store.submit(digest(self.body),self.body)
 def test_idempotence_and_shared_dataset_restart(self):
  a=self.submit();b=self.submit();self.body['requestUID']='profile2';c=self.submit()
  self.assertEqual(a['requestId'],b['requestId']);self.assertEqual(b['requestId'],c['requestId'])
  self.assertEqual(len(list(self.store.jobs.glob('*.json'))),1)
  restarted=Store(self.store.config);self.assertEqual(restarted.submit(digest(self.body),self.body)['requestId'],a['requestId'])
 def test_unapproved_worker_never_starts_process(self):
  self.submit()
  with patch('service.subprocess.Popen') as popen,patch('service.subprocess.run') as run:
   self.store.worker();popen.assert_not_called();run.assert_not_called()
  self.assertEqual(self.submit()['phase'],'AwaitingAuthorization')
 def test_target_and_contract_drift_rejected(self):
  result=self.submit();self.body['target']['availabilityZone']='wrong'
  with self.assertRaises(ValueError):self.submit()
  self.c['interval_seconds']=1800;atomic(self.root/'config.json',self.c)
  with self.assertRaises(ValueError):self.store.status(result['requestId'])
 def test_cleanup_failure_stops_queue(self):
  result=self.submit();p=self.store.jobs/(result['requestId']+'.json');job=json.loads(p.read_text());job['phase']='CleanupFailed';atomic(p,job)
  with patch('service.subprocess.Popen') as popen:self.store.worker();popen.assert_not_called()
 def test_raw_censored_and_missing_samples_not_zero(self):
  work=self.root/'work';j=Journal(work/'raw.jsonl');start=datetime(2026,12,4,tzinfo=timezone.utc)
  def row(i,valid=True):return {'cycle_id':str(i),'slot':i,'scheduled_at':iso(start+timedelta(seconds=i*900)),'config_sha256':'same','requested_count':3,'on_grid':True,'availability_usable':valid,'availability_count':1 if valid else None,'observation_censored':not valid,'supply_right_censored':not valid,'all_owned_resources_cleaned':True}
  for i in (0,1,2):j.append('CYCLE_RESULT',result=row(i))
  result=inspect_data(work,900,3,1800,self.root/'out');self.assertEqual(result['phase'],'Ready');self.assertEqual(result['historySeconds'],1800)
  trace=json.loads((self.root/'out/availability.json').read_text());self.assertEqual(result['dataSHA256'],digest(trace));self.assertEqual(trace['risk_population'],1)
  j.append('CYCLE_RESULT',result=row(3,False));result=inspect_data(work,900,3,1800,self.root/'out');self.assertEqual(result['validSamples'],0);self.assertEqual(result['phase'],'InsufficientData')
  j.append('CYCLE_RESULT',result=row(5));result=inspect_data(work,900,3,1800,self.root/'out');self.assertEqual(result['validSamples'],1)
 def test_cleanup_uses_immutable_contract_after_operator_edit(self):
  result=self.submit();job=json.loads((self.store.jobs/(result['requestId']+'.json')).read_text())
  self.c['region']='changed';atomic(self.root/'config.json',self.c)
  with self.assertRaises(ValueError):self.store.verify(job)
  _,config,_=self.store.verify(job,cleanup=True);self.assertEqual(config['region'],'ap-northeast-2')
 def test_raw_integrity_checked(self):
  work=self.root/'work';j=Journal(work/'raw.jsonl');j.append('NOTE',value='original')
  p=work/'raw.jsonl';p.write_text(p.read_text().replace('original','edited'))
  with self.assertRaises(ValueError):inspect_data(work,900,2,900,self.root/'out')

if __name__=='__main__':unittest.main()
