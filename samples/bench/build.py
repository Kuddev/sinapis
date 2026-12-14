#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Build the standalone iOS benchmark on Linux with Clang, LLD and FFmpeg."""
import argparse
import hashlib
import math
import struct
import wave
import os
from pathlib import Path
import plistlib
import shutil
import subprocess
import tempfile
import zipfile
from urllib.parse import urlsplit

HERE = Path(__file__).resolve().parent
APP = "SinapisBench"
ID = "dev.sinapis.bench"
# Public arm64 imports. The actual implementations are supplied by iOS.
IMPORTS = {
    "UIKit": ("_UIApplicationMain", "UIApplication UIButton UIColor UIFont UIImage UIImageView "
              "UILabel UIPasteboard UIResponder UIScreen UIScrollView UITableView UITableViewCell UITextField "
              "UIView UIViewController UIWindow UIPanGestureRecognizer"),
    "Foundation": ("_NSHomeDirectory _NSLog _NSRunLoopCommonModes _NSStringFromClass _NSTemporaryDirectory",
                   "NSArray NSBundle NSData NSDate NSDictionary NSFileManager NSJSONSerialization "
                   "NSMutableArray NSNumber NSRunLoop NSString NSURL NSUUID NSTimeZone NSOperationQueue NSURLRequest NSURLSession NSURLSessionConfiguration"),
    "CoreFoundation": ("___CFConstantStringClassReference", ""),
    "WebKit": ("", "WKWebView WKWebViewConfiguration"),
    "QuartzCore": ("_CACurrentMediaTime", "CADisplayLink"),
    "AVFAudio": ("_AVAudioSessionCategoryPlayback", "AVAudioPlayer AVAudioSession"),
    "AVFoundation": ("_AVMediaTypeVideo _AVCaptureDeviceTypeBuiltInWideAngleCamera",
                     "AVPlayer AVPlayerLayer AVCaptureDevice AVCaptureDeviceInput AVCaptureSession "
                     "AVCaptureVideoDataOutput"),
    "/usr/lib/libSystem.B.dylib": ("dyld_stub_binder __NSConcreteStackBlock __NSConcreteGlobalBlock __dispatch_main_q _bzero _cos _free _mach_task_self_ _malloc "
                                   "_clock_gettime_nsec_np _memcmp _memcpy _qsort _sin _sqrt _exp _task_info", ""),
    "/usr/lib/libobjc.A.dylib": ("__objc_empty_cache _objc_alloc _objc_alloc_init _objc_autoreleasePoolPop "
                                 "_objc_autoreleasePoolPush _objc_autoreleaseReturnValue _objc_getProperty "
                                 "_objc_msgSend _objc_msgSendSuper2 _objc_release _objc_retain "
                                 "_objc_retainBlock _objc_retainAutoreleasedReturnValue _objc_setProperty_atomic _objc_storeStrong",
                                 "NSObject"),
}


def stubs(folder):
    for framework, (symbols, classes) in IMPORTS.items():
        path = framework if framework.startswith("/") else (
            f"/System/Library/Frameworks/{framework}.framework/{framework}")
        text = ("--- !tapi-tbd-v3\narchs: [ arm64 ]\nplatform: ios\n"
                f"install-name: {path}\ncurrent-version: 1.0.0\ncompatibility-version: 1.0.0\n"
                "exports:\n  - archs: [ arm64 ]\n")
        for field, names in [("symbols", symbols), ("objc-classes", classes)]:
            if names:
                text += f"    {field}: [ {', '.join(names.split())} ]\n"
        stub = folder / (Path(framework).name + ".tbd")
        stub.write_text(text + "...\n", encoding="utf-8")
        yield stub


def assets(app, ffmpeg):
    cmd = [ffmpeg, "-nostdin", "-hide_banner", "-loglevel", "error", "-filter_threads", "1"]
    # A full, offline 720p/30 stream, longer than the maximum measured interval.
    subprocess.run([*cmd, "-f", "lavfi", "-i", "testsrc2=size=1280x720:rate=30:duration=24",
                    "-c:v", "libx264", "-threads", "2", "-preset", "veryfast", "-crf", "26",
                    "-pix_fmt", "yuv420p", "-movflags", "+faststart", str(app / "motion.mp4")], check=True)
    subprocess.run([*cmd, "-f", "lavfi", "-i", "mandelbrot=size=720x720:rate=1:start_scale=3:end_scale=0.002:end_pts=6",
                    "-frames:v", "6", "-threads", "1", "-q:v", "3", "-start_number", "0",
                    str(app / "tile%d.jpg")], check=True)
    cards = "".join(f'<article><img width="160" height="160" src="tile{i%6}.jpg">'
                    f'<div><b>图像研究 · {i+1:03}</b><p>缩放层次与色彩变化</p>'
                    f'<small>720 × 720 &nbsp; JPEG</small></div></article>' for i in range(160))
    (app / "page.html").write_text("""<!doctype html><html lang="zh-CN"><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<style>
body{background:#f0f4f6;color:#163343;margin:10px;font:15px system-ui}
article{display:flex;gap:14px;padding:10px;align-items:center;margin-bottom:10px;
background:white;border-radius:14px;box-shadow:0 3px 9px #21425615}
img{width:32%;height:auto;border-radius:9px}p,small{color:#507080;font-size:12px}
</style><body>""" + cards + "</body></html>", encoding="utf-8")


def reference_audio(app):
    # 整秒周期可无缝重复。左右声道频率不同，便于在宿主识别静音和错位。
    rate = 48000
    pcm = b''.join(struct.pack('<hh', *(round(1024 * math.sin(2 * math.pi * hz * n / rate))
                                        for hz in (997, 1501))) for n in range(rate))
    with wave.open(str(app / 'reference.wav'), 'wb') as output:
        output.setparams((2, 2, rate, 0, 'NONE', 'not compressed'))
        output.writeframes(pcm * 24)


def endpoint(value):
    url = urlsplit(value)
    if (not url.hostname or url.username is not None or url.password is not None or
            url.query or url.fragment or any(c.isspace() for c in value) or
            (url.scheme != "https" and not (url.scheme == "http" and url.hostname == "10.0.2.100"))):
        raise argparse.ArgumentTypeError("use an HTTPS URL or http://10.0.2.100 without credentials or query")
    return value


def build(args):
    out = args.out.expanduser().resolve()
    if out.is_relative_to(HERE.parents[1]):
        raise ValueError("--out must be outside the repository")
    out.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=out) as temp:
        folder = Path(temp)
        app = folder / "Payload" / (APP + ".app")
        app.mkdir(parents=True)
        obj = folder / "Bench.o"
        subprocess.run([args.clang, "-target", "arm64-apple-ios15.0", "-fobjc-arc", "-fblocks",
                        "-fobjc-runtime=ios-15.0", "-ffreestanding", "-fno-stack-protector",
                        "-O2", "-Wall", "-Wextra", "-Werror", "-c", "main.m", "-o", obj],
                       cwd=HERE, check=True)
        subprocess.run([args.linker, "-arch", "arm64", "-platform_version", "ios", "15.0", "15.0",
                        "-e", "_main", "-adhoc_codesign", "-S", "-o", app / APP, obj, *stubs(folder)],
                       check=True)
        info = {
            "CFBundleDevelopmentRegion": "zh_CN", "CFBundleDisplayName": "芥子性能测试",
            "CFBundleExecutable": APP, "CFBundleIdentifier": ID, "CFBundleName": APP,
            "CFBundleInfoDictionaryVersion": "6.0", "CFBundlePackageType": "APPL",
            "CFBundleShortVersionString": "1.6", "CFBundleVersion": "8",
            "BenchSuite": "typing" if args.typing else "daily" if args.daily else "touch" if args.touch else "auto",
            "NSCameraUsageDescription": "测试前后摄像头的启动和送帧速度。仅统计时间和帧数，不保存或上传画面。",
            "BenchWebURL": args.web_url, "BenchProbeURL": args.probe_url,
            "CFBundleSupportedPlatforms": ["iPhoneOS"], "DTPlatformName": "iphoneos",
            "LSRequiresIPhoneOS": True, "MinimumOSVersion": "15.0", "UIDeviceFamily": [1],
            "UIRequiredDeviceCapabilities": ["arm64"], "UILaunchScreen": {},
            "UIFileSharingEnabled": True, "LSSupportsOpeningDocumentsInPlace": True,
            "UISupportedInterfaceOrientations": ["UIInterfaceOrientationPortrait"],
        }
        if any(url.startswith("http://") for url in (args.web_url, args.probe_url)):
            info["NSLocalNetworkUsageDescription"] = "访问测试虚拟机内的网络基准页面。"
            info["NSAppTransportSecurity"] = {"NSAllowsLocalNetworking": True}
        (app / "Info.plist").write_bytes(plistlib.dumps(info))
        (app / "PkgInfo").write_bytes(b"APPL????")
        shutil.copyfile(HERE.parent / "hello" / "LICENSE", app / "LICENSE")
        if args.daily:
            reference_audio(app)
        if not args.assets_ipa:
            assets(app, args.ffmpeg)
        archive = folder / (APP + ".ipa")
        with zipfile.ZipFile(archive, "w", compression=zipfile.ZIP_DEFLATED) as z:
            if args.assets_ipa:
                # 只复用测试资源，禁止导入旧包的可执行文件或签名。
                with zipfile.ZipFile(args.assets_ipa) as old:
                    for name in ['motion.mp4', 'page.html', *(f'tile{i}.jpg' for i in range(6))]:
                        key = f'Payload/{APP}.app/{name}'
                        if old.getinfo(key).file_size > 64 << 20:
                            raise ValueError('oversize fixture ' + name)
                        z.writestr(old.getinfo(key), old.read(key))
            for item in sorted(app.iterdir()):
                member = zipfile.ZipInfo(item.relative_to(folder).as_posix(), (2026, 1, 1, 0, 0, 0))
                member.create_system = 3
                member.external_attr = (0o100755 if item.name == APP else 0o100644) << 16
                member.compress_type = zipfile.ZIP_DEFLATED
                z.writestr(member, item.read_bytes())
        dest = out / archive.name
        digest = hashlib.sha256(archive.read_bytes()).hexdigest()
        archive.replace(dest)
        (out / (dest.name + ".sha256")).write_text(f"{digest}  {dest.name}\n", encoding="utf-8")
        print(f"{dest}  {digest}")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--out", type=Path, default=Path.home() / ".local/state/sinapis/bench")
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--touch", action="store_true", help="only run the three interactive touch scenes")
    mode.add_argument("--typing", action="store_true", help="native text entry, backspace and submit")
    mode.add_argument("--daily", action="store_true", help="audio playback alone and with photo and web scrolling")
    parser.add_argument("--assets-ipa", type=Path, help="reuse fixtures from a trusted local SinapisBench IPA")
    parser.add_argument("--ffmpeg", default="ffmpeg")
    parser.add_argument("--clang", default=os.getenv("CLANG", "clang"))
    parser.add_argument("--linker", default=os.getenv("LD64_LLD", shutil.which("ld64.lld")
                                                      or "/usr/lib/llvm-18/bin/ld64.lld"))
    parser.add_argument("--web-url", type=endpoint, default="https://www.w3.org/TR/css-color-3/")
    parser.add_argument("--probe-url", type=endpoint, default="https://example.com/")
    build(parser.parse_args())
