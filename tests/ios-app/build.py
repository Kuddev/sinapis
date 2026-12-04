#!/usr/bin/env python3
"""Build an ad-hoc signed iPhone IPA with the macOS runner's installed SDK."""
import hashlib
import json
import pathlib
import plistlib
import subprocess
import zipfile

root = pathlib.Path(__file__).resolve().parent
output = root.parents[1] / 'build/ios-acceptance'
app = output / 'Payload/SinapisAcceptance.app'
app.mkdir(parents=True, exist_ok=True)
sdk = subprocess.check_output(['xcrun', '--sdk', 'iphoneos', '--show-sdk-path'], text=True).strip()
subprocess.run(['xcrun', '--sdk', 'iphoneos', 'clang', '-arch', 'arm64', '-isysroot', sdk,
                '-miphoneos-version-min=17.0', '-fobjc-arc', '-O2', '-Wall', '-Wextra',
                '-framework', 'UIKit', '-framework', 'Foundation', '-framework', 'QuartzCore',
                '-framework', 'CoreGraphics',
                str(root / 'main.m'), '-o', str(app / 'SinapisAcceptance')], check=True)
(app / 'Info.plist').write_bytes(plistlib.dumps({
    'CFBundleIdentifier': 'dev.sinapis.acceptance', 'CFBundleExecutable': 'SinapisAcceptance',
    'CFBundleName': 'Sinapis Acceptance', 'CFBundleDisplayName': 'Sinapis Test',
    'CFBundlePackageType': 'APPL', 'CFBundleVersion': '1', 'CFBundleShortVersionString': '1.0',
    'MinimumOSVersion': '17.0', 'UIDeviceFamily': [1, 2], 'LSRequiresIPhoneOS': True,
    'CADisableMinimumFrameDurationOnPhone': True, 'UILaunchScreen': {},
    'UISupportedInterfaceOrientations': ['UIInterfaceOrientationPortrait'],
}))
subprocess.run(['codesign', '--force', '--sign', '-', '--timestamp=none', str(app)], check=True)
ipa = output / 'sinapis-acceptance.ipa'
with zipfile.ZipFile(ipa, 'w', zipfile.ZIP_DEFLATED) as archive:
    for file in sorted(app.rglob('*')):
        if file.is_file():
            archive.write(file, file.relative_to(output))
digest = hashlib.sha256(ipa.read_bytes()).hexdigest()
(output / 'SHA256SUMS.txt').write_text(f'{digest}  {ipa.name}\n', encoding='utf-8')
print(json.dumps({'ipa': str(ipa), 'bytes': ipa.stat().st_size, 'sha256': digest}))
