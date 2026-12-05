#!/usr/bin/env python3
"""Check the compiled TCG wait limits and malformed environment overrides."""
import os
from pathlib import Path
import subprocess
import sys

binary = str(Path(sys.argv[1]).resolve())
cases = [(None, 10), ('', 10), ('1', 1), ('2', 2), ('10', 10), ('100', 100),
         ('0', 10), ('-1', 10), ('101', 10), ('1x', 10), (' 2', 10), ('9'*100, 10)]
for value, scale in cases:
    env = dict(os.environ)
    env.pop('VPHONE_RESTORE_TIMEOUT_SCALE', None)
    if value is not None:
        env['VPHONE_RESTORE_TIMEOUT_SCALE'] = value
    result = subprocess.run([binary], env=env, capture_output=True, text=True,
                            timeout=5, check=True)
    assert result.stdout.split() == [str(10000*scale), str(300000*scale), '4294967295'], result
print(f'{len(cases)} native restore timeout checks passed')
