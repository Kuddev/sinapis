#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Check the packaged iPhone app, generated assets and measurement primitives."""
import argparse
import hashlib
import json
from pathlib import Path
import plistlib
import struct
import subprocess
import tempfile
import zipfile

from build import APP, HERE, ID, endpoint


def probe(data):
    result = subprocess.run(["ffprobe", "-v", "error", "-select_streams", "v:0",
                             "-show_streams", "-of", "json", "pipe:0"], input=data,
                            stdout=subprocess.PIPE, check=True)
    return json.loads(result.stdout)["streams"][0]


def check(ipa):
    with tempfile.TemporaryDirectory() as d:
        binary = Path(d) / "metrics"
        subprocess.run(["cc", "-std=c11", "-Wall", "-Wextra", "-Werror", "-O2",
                        HERE / "test_metrics.c", "-lm", "-o", binary], check=True)
        subprocess.run([binary], check=True)

    digest = hashlib.sha256(ipa.read_bytes()).hexdigest()
    assert digest == ipa.with_suffix(".ipa.sha256").read_text().split()[0]
    with zipfile.ZipFile(ipa) as z:
        assert z.testzip() is None
        root = f"Payload/{APP}.app/"
        info = plistlib.loads(z.read(root + "Info.plist"))
        assert info["CFBundleIdentifier"] == ID and info["CFBundleExecutable"] == APP
        version = tuple(map(int, info["CFBundleShortVersionString"].split(".")))
        if version >= (1, 3):
            assert info.get("NSCameraUsageDescription")
            for key in ("BenchProbeURL", "BenchWebURL"):
                assert endpoint(info[key]) == info[key]
            assert not info.get("NSAppTransportSecurity", {}).get("NSAllowsArbitraryLoads")
        assert z.getinfo(root + APP).external_attr >> 16 & 0o111
        binary = z.read(root + APP)
        if version >= (1, 3):
            for selector in (b"requestAccessForMediaType:completionHandler:",
                             b"captureOutput:didOutputSampleBuffer:fromConnection:",
                             b"dataTaskWithRequest:completionHandler:", b"loadRequest:"):
                assert selector in binary, selector
        if version >= (1, 4):
            assert info["BenchSuite"] in {"auto", "touch", "daily", "typing"}
            if info["BenchSuite"] == "typing":
                for key in (b"becomeFirstResponder", b"first_edit_ms", b"mismatches", b"submit_ms"):
                    assert key in binary
            if info["BenchSuite"] == "daily":
                import io
                import wave
                with wave.open(io.BytesIO(z.read(root + "reference.wav"))) as tone:
                    assert tone.getparams()[:4] == (2, 2, 48000, 24 * 48000)
                for key in (b"music-photos", b"music-web", b"deviceCurrentTime", b"stalls_over_40ms"):
                    assert key in binary
            for symbol in (b"inertia", b"snap", b"cards", b"reveal", b"touch-list",
                           b"touch-pages", b"touch-drag", b"panGestureRecognizer",
                           b"setPagingEnabled:", b"translationInView:", b"event_lag_p95_ms"):
                assert symbol in binary, symbol
        magic, cpu, _, kind = struct.unpack_from("<IIII", z.read(root + APP))
        assert (magic, cpu, kind) == (0xfeedfacf, 0x100000c, 2)
        video = probe(z.read(root + "motion.mp4"))
        assert (video["codec_name"], video["width"], video["height"]) == ("h264", 1280, 720)
        assert video["r_frame_rate"] == "30/1" and int(video["nb_frames"]) == 720
        html = z.read(root + "page.html").decode("utf-8")
        assert html.count("<article>") == 160
        images = set()
        for i in range(6):
            filename = f"tile{i}.jpg"
            assert filename in html
            image = z.read(root + filename)
            stream = probe(image)
            assert (stream["codec_name"], stream["width"], stream["height"]) == ("mjpeg", 720, 720)
            images.add(image)
        assert len(images) == 6
    print(f"OK  {ipa}  {digest}")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("ipa", type=Path)
    check(parser.parse_args().ipa)
