import dataclasses,json,tempfile,unittest,io,hashlib
from pathlib import Path
from unittest.mock import Mock,patch
import train_resnet18 as train
import observation_window as window
import test_train

class WindowTests(unittest.TestCase):
 def cfg(self,**kw):return dataclasses.replace(test_train.config(),goal_steps=0,observation_control='/control/window.json',**kw)
 def data(self):return {'schema_version':1,'run_id':'test-run','world_size':2,'clock':'UTC-unix-seconds','start_unix_seconds':1000,'end_unix_seconds':1060}
 def test_config_requires_explicit_timed_mode(self):
  env={'RANK':'0','WORLD_SIZE':'2','EVAL_RUN_ID':'test-run','EVAL_GOAL_STEPS':'0','EVAL_OBSERVATION_CONTROL':'/control/window.json'}
  c=train.parse_config([],env);self.assertEqual(window.step_limit(c),2**63-1)
  for k,v in [('EVAL_GOAL_STEPS','4800'),('EVAL_OBSERVATION_CONTROL','relative')]:
   with patch('sys.stderr',io.StringIO()),self.assertRaises(SystemExit):train.parse_config([],dict(env,**{k:v}))
 def test_legacy_digest_unchanged(self):
  c=test_train.config();d=dataclasses.asdict(c);d.pop('observation_control')
  for k in ['rank','local_rank','data_root','model','model_root','sequence_length']:d.pop(k)
  d.update(dataset='cifar10-train',dataset_size=50000,model='resnet18-cifar-stem',data_recipe='step-shuffle-crop-flip-v1')
  self.assertEqual(train.contract_digest(c,50000),hashlib.sha256(json.dumps(d,sort_keys=True).encode()).digest())
 def test_window_identity_and_finite_time(self):
  for patcher in [{'run_id':'other'},{'world_size':4},{'end_unix_seconds':float('nan')},{'end_unix_seconds':1000},{'clock':'relative'}]:
   with self.assertRaises(ValueError):window.validate_window(dict(self.data(),**patcher),'test-run',2)
 def test_restore_does_not_restart_absolute_window(self):
  with tempfile.TemporaryDirectory() as tmp:
   path=Path(tmp)/'window.json';path.write_text(json.dumps(self.data()));cfg=dataclasses.replace(self.cfg(),observation_control=str(path))
   for _ in range(2):
    w=window.WindowBoundary(cfg,Mock(),None,Mock());self.assertEqual(w.local_code(1059),0);self.assertEqual(w.local_code(1060),1)
 def test_missing_file_has_finite_wait(self):
  w=window.WindowBoundary(self.cfg(),Mock(),None,Mock());w.wait_started-=121;self.assertEqual(w.local_code(1000),2)
 def test_rank0_error_is_broadcast_before_raising(self):
  torch=Mock();torch.tensor.return_value.item.return_value=2
  w=window.WindowBoundary(self.cfg(),torch,'cpu',Mock());w.wait_started-=121
  with self.assertRaises(RuntimeError):w.reached(1)
  torch.distributed.broadcast.assert_called_once();self.assertEqual(torch.tensor.call_args.args[0],[2])
 def test_timed_zero_goal_still_performs_updates(self):
  opt,fluidcr,torch=test_train.RuntimeTests().fixture(0);events=Mock()
  with patch.object(window,'WindowBoundary') as boundary:
   boundary.return_value.reached.return_value=True
   step=train.train_updates(self.cfg(),fluidcr,torch,Mock(),opt,[(Mock(),Mock())],'cpu',events)
  self.assertEqual(step,1);events.emit.assert_called();boundary.return_value.reached.assert_called_once_with(1)
 def test_positive_step_limits_remain_legacy(self):self.assertEqual(window.step_limit(test_train.config()),5)
if __name__=='__main__':unittest.main()
