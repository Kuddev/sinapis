#!/usr/bin/env python3
"""Smoke-test native restore-core argument and local source validation."""
from pathlib import Path
import subprocess,sys,tempfile
binary=Path(sys.argv[1]).resolve()
help_result=subprocess.run([str(binary),'--help'],capture_output=True,text=True,timeout=10)
assert help_result.returncode==0 and '--restore-dir' in help_result.stdout,help_result
assert '--boot-ramdisk' in help_result.stdout,help_result
missing=subprocess.run([str(binary)],capture_output=True,text=True,timeout=10)
assert missing.returncode==2,missing
with tempfile.TemporaryDirectory() as directory:
 result=subprocess.run([str(binary),'--restore-dir',directory+'/not-present','--cache-dir',directory,
   '--ecid','123456789','--vusb','127.0.0.1:1','--usbmux','127.0.0.1:2'],capture_output=True,text=True,timeout=10)
 assert result.returncode==1 and 'restore result' in result.stderr,result
with tempfile.TemporaryDirectory() as directory:
 for ecid in ['10000000000000000', '-1', 'garbage', '0']:
  result=subprocess.run([str(binary),'--restore-dir',directory,'--cache-dir',directory,
    '--ecid',ecid,'--vusb','127.0.0.1:1','--usbmux','127.0.0.1:2'],capture_output=True,text=True,timeout=10)
  assert result.returncode==2,result
with tempfile.TemporaryDirectory() as directory:
 result=subprocess.run([str(binary),'--restore-dir',directory,'--cache-dir',directory,
   '--ecid','123456789','--vusb','127.0.0.1:1','--usbmux','127.0.0.1:2',
   '--boot-ramdisk','--shsh-only'],capture_output=True,text=True,timeout=10)
 assert result.returncode==2,result
print('8 native restore-core validation cases passed')
