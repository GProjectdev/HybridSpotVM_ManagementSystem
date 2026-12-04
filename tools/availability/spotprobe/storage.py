"""Crash-safe state and append-only hash-chained SDK evidence."""
import fcntl
import json
import os
from contextlib import contextmanager
from pathlib import Path
from .model import canonical,digest,utcnow,iso

def atomic(path, value):
 path=Path(path);path.parent.mkdir(parents=True,exist_ok=True,mode=0o700)
 tmp=path.with_name(path.name+'.tmp')
 with tmp.open('w') as f:
  os.chmod(tmp,0o600);json.dump(value,f,sort_keys=True,ensure_ascii=False,allow_nan=False);f.flush();os.fsync(f.fileno())
 os.replace(tmp,path)
 fd=os.open(path.parent,os.O_DIRECTORY)
 try:os.fsync(fd)
 finally:os.close(fd)

@contextmanager
def locked(path):
 path=Path(path);path.parent.mkdir(parents=True,exist_ok=True,mode=0o700)
 with path.open('a') as f:
  os.chmod(path,0o600)
  fcntl.flock(f,fcntl.LOCK_EX|fcntl.LOCK_NB)
  try:yield
  finally:fcntl.flock(f,fcntl.LOCK_UN)

def safe_json(v):
 return json.loads(json.dumps(v,default=lambda x:x.isoformat() if hasattr(x,'isoformat') else str(x)))

class Journal:
 def __init__(self,path):
  self.path=Path(path);self.path.parent.mkdir(parents=True,exist_ok=True,mode=0o700)
  self._signature=None;self._sequence=0;self._last=''
 def signature(self):
  if not self.path.exists():return None
  s=self.path.stat();return (s.st_ino,s.st_size,s.st_mtime_ns)
 def read(self):
  if not self.path.exists():return []
  rows=[];previous=''
  for line in self.path.read_text().splitlines():
   obj=json.loads(line);sha=obj.pop('sha256')
   if obj['previous_sha256']!=previous or digest(obj)!=sha:raise ValueError('RAW_JOURNAL_INTEGRITY_ERROR')
   obj['sha256']=sha;rows.append(obj);previous=sha
  self._signature=self.signature();self._sequence=len(rows);self._last=previous
  return rows
 def append(self,kind,**fields):
  with locked(str(self.path)+'.lock'):
   if self._sequence and not self.path.exists():raise ValueError('RAW_JOURNAL_DISAPPEARED')
   if self.signature()!=self._signature:self.read()
   obj={'sequence':self._sequence,'previous_sha256':self._last,
      'recorded_at':iso(utcnow()),'kind':kind,**safe_json(fields)}
   obj['sha256']=digest(obj)
   with self.path.open('ab') as f:
    os.chmod(self.path,0o600);f.write(canonical(obj)+b'\n');f.flush();os.fsync(f.fileno())
   self._signature=self.signature();self._sequence+=1;self._last=obj['sha256']
   return obj
