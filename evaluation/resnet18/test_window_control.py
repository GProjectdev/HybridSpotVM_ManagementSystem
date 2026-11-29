import unittest,tempfile,pathlib,json
from window_control import control_from_receipts,publish_once
class ControlTests(unittest.TestCase):
 def fixture(self):
  r={'run_id':'test','world_size':2,'rank_pod_uids':{'0':'pod0','1':'pod1'}}
  e=[{'run_id':'test','world_size':2,'rank':i,'pod_uid':'pod'+str(i),'event':'step','global_step':1,'timestamp':'2026-11-30T00:00:0'+str(i)+'Z'} for i in range(2)]
  return r,e
 def test_all_rank_anchor(self):
  r,e=self.fixture();d=control_from_receipts(r,e,9000,1795996810);self.assertEqual(d['start_unix_seconds'],1795996801);self.assertEqual(d['end_unix_seconds'],1796005801)
 def test_missing_or_foreign_rank_fails(self):
  r,e=self.fixture();e[1]['pod_uid']='old';
  with self.assertRaises(ValueError):control_from_receipts(r,e,9000,1795996810)
 def test_stale_receipts_do_not_start_a_new_clock(self):
  r,e=self.fixture()
  with self.assertRaises(ValueError):control_from_receipts(r,e,9000,1795997100)
 def test_once_and_atomic(self):
  with tempfile.TemporaryDirectory() as tmp:
   p=pathlib.Path(tmp)/'control.json';publish_once(p,{'a':1})
   with self.assertRaises(FileExistsError):publish_once(p,{'a':2})
   self.assertEqual(json.loads(p.read_text()),{'a':1});self.assertEqual(len(list(pathlib.Path(tmp).iterdir())),1)
if __name__=='__main__':unittest.main()
