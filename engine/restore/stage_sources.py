#!/usr/bin/env python3
"""Stage the pinned open-source restore inputs outside the repository.

No binary or Apple asset is fetched. Source files remain available beside the
build artifacts for license/source packaging.
"""
from pathlib import Path
import hashlib
import json
import sys
import urllib.request

ROOT = Path(__file__).resolve().parent
manifest = json.loads((ROOT / 'sources.json').read_text(encoding='utf-8'))
target = Path(sys.argv[1]).resolve()
target.mkdir(parents=True, exist_ok=True)
for item in manifest['files']:
    output = target / item['path']
    output.parent.mkdir(parents=True, exist_ok=True)
    if output.is_file() and hashlib.sha256(output.read_bytes()).hexdigest() == item['sha256']:
        continue
    request = urllib.request.Request(item['url'], headers={'User-Agent': 'Sinapis native restore source builder'})
    with urllib.request.urlopen(request, timeout=30) as response:
        data = response.read(2 * 1024 * 1024 + 1)
    if len(data) > 2 * 1024 * 1024 or hashlib.sha256(data).hexdigest() != item['sha256']:
        raise SystemExit('source hash mismatch: ' + item['path'])
    output.write_bytes(data)
print(target)
