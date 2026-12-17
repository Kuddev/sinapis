#!/usr/bin/env python3
"""Collect and compare SinapisBench CADisplayLink reports from vphoned."""
import argparse
from bisect import bisect_left
from collections import Counter
from concurrent.futures import ThreadPoolExecutor
import http.client
from io import BytesIO
import json
import math
import os
from pathlib import Path
import plistlib
import re
import socket
import subprocess
import sys
import tempfile
import time
from urllib.parse import quote
import uuid
from xml.parsers.expat import ExpatError
import zipfile


BUNDLE = "dev.sinapis.bench"
LIMIT = 4 << 20
NETWORK = (OSError, http.client.HTTPException)


class LaunchUnconfirmed(ValueError):
    """vphoned refused the launch but the app may still enter the foreground."""


def report_path(container):
    # Never use arbitrary guest paths from the CLI or the install receipt.
    if not isinstance(container, str) or not re.fullmatch(
            r"(?:/private)?/var/mobile/Containers/Data/Application/"
            r"[0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}/?", container):
        raise ValueError("invalid iOS application data container")
    return container.rstrip("/") + "/Documents/SinapisBench.json"


def endpoint(path):
    return "/v1/files/content?path=" + quote(path, safe="")


def bench_ipa(path):
    data = path.read_bytes()
    with zipfile.ZipFile(BytesIO(data)) as ipa:
        entries = [f for f in ipa.infolist() if re.fullmatch(r"Payload/[^/]+\.app/Info\.plist", f.filename)]
        if len(entries) != 1 or entries[0].file_size > 1 << 20:
            raise ValueError("expected one app with a valid Info.plist")
        info = plistlib.loads(ipa.read(entries[0]))
        if not isinstance(info, dict) or info.get("CFBundleIdentifier") != BUNDLE:
            raise ValueError("IPA does not contain " + BUNDLE)
    return data


class Guest:
    def __init__(self, unix, tcp, deadline):
        self.unix = unix
        self.deadline = deadline
        self.sequence = 0
        self.port = 80
        if not unix:
            match = re.fullmatch(r"(?:127\.0\.0\.1|localhost):([0-9]{1,5})", tcp)
            if not match or not 0 < int(match[1]) < 65536:
                raise ValueError("expected 127.0.0.1:PORT")
            self.port = int(match[1])

    def request(self, verb, url, data=None, timeout=360):
        timeout = min(timeout, self.deadline - time.monotonic())
        if timeout <= 0:
            raise TimeoutError("deadline expired")
        conn = http.client.HTTPConnection("127.0.0.1", self.port, timeout=timeout)
        try:
            if self.unix:
                conn.sock = socket.socket(socket.AF_UNIX)
                conn.sock.settimeout(timeout)
                conn.sock.connect(self.unix)
            headers = {"Connection": "close"}
            if data is not None:
                headers["Content-Type"] = "application/json" if verb == "POST" else "application/octet-stream"
            conn.request(verb, url, data, headers)
            response = conn.getresponse()
            raw = response.read(LIMIT + 1)
            if len(raw) > LIMIT:
                raise ValueError("reply exceeds 4 MiB")
            if verb == "GET" and response.status == 404:
                return None
            if response.status >= 500:
                raise ConnectionError(f"{verb} HTTP {response.status}")
            if not (200 <= response.status < 300 or verb == "POST" and response.status == 400):
                raise ValueError(f"{verb} HTTP {response.status}")
            doc = json.loads(raw)
            if not isinstance(doc, dict) or response.status == 400 and not doc.get("error"):
                raise ValueError(f"invalid {verb} reply")
            return doc
        finally:
            conn.close()

    def rpc(self, method, timeout=360, **params):
        self.sequence += 1
        data = json.dumps(dict(method=method, params=params, id=self.sequence)).encode()
        doc = self.request("POST", "/v1/rpc", data, timeout)
        if "id" in doc and (type(doc["id"]) is not int or doc["id"] != self.sequence):
            raise ValueError(f"{method} reply ID mismatch")
        if doc.get("error") is not None:
            if (method == "apps.launch" and params.get("bundle_id") == BUNDLE
                    and doc["error"] == {"code": "failed", "message": "launch refused: " + BUNDLE}):
                raise LaunchUnconfirmed(doc["error"]["message"])
            message = str(doc["error"])[:512]
            if (method == "files.read" and "method" not in message.lower() and
                    re.search(r"not[_ ]?found|no such file|ENOENT", message, re.I)):
                return None
            raise ValueError(f"{method} failed {message}")
        result = doc.get("result")
        if not isinstance(result, dict) or result.get("error") is not None:
            raise ValueError(f"invalid {method} response")
        return result

    def container(self, ipa):
        if ipa:
            data = bench_ipa(ipa)
            path = f"/var/root/Library/Caches/sinapis-{uuid.uuid4().hex}.ipa"
            receipt = self.request("PUT", endpoint(path), data)
            result = receipt.get("result")
            confirmed = (receipt.get("ok") is True and "result" not in receipt or
                         isinstance(result, dict) and result.get("path") == path and result.get("size") == len(data))
            if receipt.get("error") is not None or receipt.get("ok") is False or not confirmed:
                raise ValueError("invalid IPA upload receipt")
            app = self.rpc("apps.install", path=path)
            if app.get("containerized") is not True or str(app.get("registration")).lower() != "user":
                raise ValueError("guest did not confirm a containerized user app")
        else:
            app = self.rpc("apps.data_dir", bundle_id=BUNDLE)
        if app.get("bundle_id") != BUNDLE:
            raise ValueError("unexpected guest bundle ID")
        return app.get("data_container" if ipa else "data_path")

    def read(self, path):
        # The Sinapis TCP bridge permits RPC and uploads only.
        if self.unix:
            return self.request("GET", endpoint(path), timeout=45)
        result = self.rpc("files.read", timeout=45, path=path, limit=1 << 20)
        if result is None:
            return None
        if (result.get("path") != path or result.get("truncated") is not False or
                result.get("encoding") != "utf8" or not isinstance(result.get("content"), str)):
            raise ValueError("truncated or unexpected files.read reply")
        return json.loads(result["content"])


def number(value):
    return type(value) in (int, float) and 0 <= value < math.inf


def validate(report):
    if (not isinstance(report, dict) or type(report.get("schema")) is not int or report["schema"] != 1 or
            not isinstance(report.get("run_id"), str) or not report["run_id"].strip() or
            type(report.get("complete")) is not bool or not isinstance(report.get("scenes"), list)):
        raise ValueError("invalid SinapisBench report")
    seen = set()
    for scene in report["scenes"]:
        if not isinstance(scene, dict) or not isinstance(scene.get("id"), str) or not scene["id"].strip():
            raise ValueError("missing scene ID")
        if scene["id"] in seen:
            raise ValueError("duplicate scene ID " + scene["id"])
        seen.add(scene["id"])
    return report


def save(path, report):
    f = tempfile.NamedTemporaryFile(dir=path.parent, delete=False, mode="w", encoding="utf-8")
    try:
        with f:
            json.dump(report, f, ensure_ascii=False, allow_nan=False, indent=2)
        # Windows 读者未共享删除权限时会短暂拒绝替换。保留上一份完整报告，
        # 只重试同一临时文件的原子替换，持续拒绝或其他错误仍交给调用方。
        for delay in (0.02, 0.04, 0.08, 0.16, 0.32, None):
            try:
                os.replace(f.name, path)
                break
            except PermissionError as error:
                if delay is None or getattr(error, "winerror", None) not in (5, 32):
                    raise
                time.sleep(delay)
    finally:
        Path(f.name).unlink(missing_ok=True)


class DisplaySamples:
    """Bracket each F7 sample with two reports from the same active scene."""

    def __init__(self, args):
        self.tool = args.capture.resolve()
        self.bundle = args.bundle.resolve()
        self.qmp = args.qmp
        self.path = args.out.with_name(args.out.name + ".f7.json")
        if self.path.exists() or not self.tool.is_file() or not self.bundle.is_dir():
            raise ValueError("expected a capture executable, VM directory and new F7 report path")
        self.rows = {}
        self.pending = None

    def observe(self, doc, deadline):
        active = doc.get("active")
        if self.pending is not None:
            name, count = self.pending
            row = self.rows[name]
            confirmed = (active == name and doc.get("measuring") is True
                         and len(doc["scenes"]) == count and not doc["complete"])
            row["status"] = "ok" if confirmed else "crossed_boundary"
            self.pending = None
            self.save(doc)

        if (doc["complete"] or doc.get("measuring") is not True or not isinstance(active, str)
                or not active or active in self.rows
                or deadline - time.monotonic() < 13):
            return False
        # The capture CLI holds the same exclusive display lock as the UI.
        # Keep the screenshot private and persist only numeric sampling data.
        row = self.rows[active] = {"status": "unconfirmed"}
        self.save(doc)
        with tempfile.TemporaryDirectory(dir=self.path.parent) as tmp:
            folder = Path(tmp) / "frames"
            command = [str(self.tool), "-qmp", self.qmp, "-bundle", str(self.bundle),
                       "-output", str(folder), "-timeout", "5s", "-sample-duration", "2s", "-fps", "60"]
            try:
                subprocess.run(command, check=True, timeout=12, stdout=subprocess.DEVNULL)
                result = json.loads((folder / "capture.json").read_bytes())
                sample = result.get("sampling") if isinstance(result, dict) else None
                if (not isinstance(sample, dict) or sample.get("complete") is not True or
                        not number(sample.get("observed_seconds")) or sample["observed_seconds"] <= 0 or
                        not number(sample.get("observed_content_changes_per_second")) or
                        not number(sample.get("sequence_gaps")) or
                        ("content_intervals" in sample and not isinstance(sample["content_intervals"], dict))):
                    raise ValueError("missing F7 sampling data")
            except (OSError, subprocess.SubprocessError, ValueError) as err:
                print("F7", active, "capture failed", err, file=sys.stderr)
                row["status"] = "capture_failed"
            else:
                row["sampling"] = sample
                self.pending = (active, len(doc["scenes"]))
        self.save(doc)
        return self.pending is not None

    def save(self, doc):
        save(self.path, dict(schema=1, run_id=doc["run_id"], scenes=self.rows))

    def summarize(self, report):
        valid = True
        for scene in report["scenes"]:
            name = scene["id"]
            row = self.rows.setdefault(name, {"status": "missed"})
            status = row["status"]
            if status != "ok":
                print("F7", name, status)
                valid = False
                continue
            sample = row["sampling"]
            spans = sample.get("content_intervals") or {}
            print("F7", name, "rgb_changes_per_s", round(sample["observed_content_changes_per_second"], 2),
                  "p95_ms", spans.get("p95_ms", "-"), "gaps", sample.get("sequence_gaps", "-"),
                  "callback_p95_ms", scene.get("p95_ms", "-"))
        self.save(report)
        return valid


TOUCH_SCENES = ("touch-list", "touch-pages", "touch-drag")


def touch_endpoint(value):
    match = re.fullmatch(r"(?:tcp://)?(?:localhost|127\.0\.0\.1):([0-9]{1,5})", value)
    if match and 0 < int(match[1]) < 65536:
        return socket.AF_INET, ("127.0.0.1", int(match[1]))
    path = value.removeprefix("unix:")
    if not path or ":" in path or not hasattr(socket, "AF_UNIX"):
        raise ValueError("expected a local QMP socket path or 127.0.0.1:PORT")
    return socket.AF_UNIX, path


class Tablet:
    """One contact per QMP connection. Keep event syncs separate like NativeDisplay."""

    def __init__(self, sock, stream):
        self.sock, self.stream = sock, stream
        self.sequence = 0
        if not isinstance(self.reply().get("QMP"), dict):
            raise ValueError("invalid QMP greeting")
        self.command("qmp_capabilities")

    def reply(self):
        for _ in range(64):
            msg = json.loads(self.stream.readline(65536))
            if not isinstance(msg, dict):
                raise ValueError("invalid QMP reply")
            if "event" not in msg:
                return msg
        raise ValueError("missing QMP reply")

    def command(self, name, **args):
        self.sequence += 1
        req = dict(execute=name, arguments=args, id=self.sequence)
        self.sock.sendall(json.dumps(req).encode() + b"\n")
        msg = self.reply()
        if (type(msg.get("id")) is not int or msg["id"] != self.sequence or
                "return" not in msg or "error" in msg):
            raise ValueError("QMP command failed: " + name)

    def point(self, xy, down):
        events = [dict(type="abs", data=dict(axis=axis, value=round(pos * 32767)))
                  for axis, pos in zip("xy", xy)]
        if down is not None:
            events.append(dict(type="btn", data=dict(button="left", down=down)))
        self.command("input-send-event", events=events)

    def type_search(self, burst=False):
        # 只发送 IPA 预设的序列，每次按下都在独立的 QMP 事件中释放。
        for code in (*"fastx", "backspace", *"qvm", "ret"):
            key = dict(type="qcode", data=code)
            try:
                self.command("input-send-event", events=[dict(type="key", data=dict(key=key, down=True))])
                if not burst:
                    time.sleep(.035)
            finally:
                self.command("input-send-event", events=[dict(type="key", data=dict(key=key, down=False))])
            if not burst:
                time.sleep(.115)

    def swipe(self, scene, index, duration):
        pos = position(scene, index, 0)
        try:
            self.point(pos, True)
            start = time.monotonic()
            # Skip missed samples under load instead of replaying a burst.
            while True:
                elapsed = time.monotonic() - start
                tick = min((int(elapsed * 60) + 1) / 60, duration)
                time.sleep(max(0, tick - elapsed))
                t = min(1, (time.monotonic() - start) / duration)
                pos = position(scene, index, t)
                self.point(pos, None)
                if t == 1:
                    break
        finally:
            self.point(pos, False)


def position(scene, index, t):
    direction = 1 if index % 2 == 0 else -1
    if scene == "touch-drag":
        phase = math.tau * (t - math.sin(math.tau * t) / math.tau)
        return .5 + direction * .28 * math.sin(phase), .5 + .17 * math.sin(2 * phase)
    # Alternate deliberate pulls and quicker flicks with high release velocity.
    progress = t*t if index % 4 >= 2 else t*t*(3 - 2*t)
    offset = direction * (.5 - progress)
    if scene == "touch-list":
        return .5 + .025 * math.sin(math.pi*t), .515 + .39 * offset
    return .5 + .61 * offset, .51 + .015 * math.sin(math.pi*t)


class TouchDriver:
    def __init__(self, endpoint, typing=False, burst=False):
        self.burst = burst
        self.family, self.address = touch_endpoint(endpoint)
        self.sent = dict.fromkeys(("typing",) if typing else TOUCH_SCENES, 0)

    def observe(self, doc, guest, sampled, path=None):
        active = doc.get("active")
        if (doc["complete"] or doc.get("measuring") is not True or active not in self.sent
                or any(s["id"] == active or s.get("status") == "interrupted" for s in doc["scenes"])):
            return
        index = self.sent[active]
        if active == "typing" and index:
            return
        duration = 1.35 if active == "touch-drag" else (.61 if index % 4 < 2 else .26)
        if active == "typing":
            duration = 2
        if guest.deadline - time.monotonic() < duration + 1:
            return
        try:
            # Windows 上焦点查询可能超过两秒，不能在等待客体时占用控制端口。
            probe_start = time.monotonic()
            front = guest.rpc("apps.foreground", timeout=10)
            probe_ms = (time.monotonic() - probe_start) * 1000
            if front.get("bundle_id") != BUNDLE or front.get("verified") is not True:
                raise ValueError("SinapisBench foreground not verified, touch cancelled")
            if time.monotonic() - sampled > 2:
                # 慢响应后必须重新确认轮次和场景，不能把本次手势发到下一场。
                sampled = time.monotonic()
                fresh = guest.read(path) if path else None
                if (not fresh or validate(fresh)["run_id"] != doc["run_id"] or fresh["complete"]
                        or fresh.get("active") != active or fresh.get("measuring") is not True
                        or len(fresh["scenes"]) != len(doc["scenes"])):
                    print("touch", active, "scene changed, skipped", flush=True)
                    return
        except NETWORK as error:
            print("touch", active, "foreground or report unavailable, skipped", error, file=sys.stderr)
            return
        with socket.socket(self.family) as sock:
            sock.settimeout(1)
            sock.connect(self.address)
            if self.family == socket.AF_INET:
                sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
            with sock.makefile("rb") as stream:
                tablet = Tablet(sock, stream)
                if time.monotonic() - sampled > 2 or guest.deadline - time.monotonic() <= duration:
                    print("touch", active, "stale scene, skipped", flush=True)
                    return
                # Windows 的 perf_counter_ns 和引擎 touchrep 都来自 QPC，可逐次核对 USB 收取情况。
                start_ns = time.perf_counter_ns()
                first = tablet.sequence
                if active == "typing":
                    print("typing mode", "burst" if self.burst else "paced", flush=True)
                    tablet.type_search(burst=self.burst)
                else:
                    tablet.swipe(active, index, duration)
                end_ns = time.perf_counter_ns()
                self.sent[active] += 1
                print("touch", active, "sent", self.sent[active], "foreground_ms", round(probe_ms, 2),
                      "qmp_events", tablet.sequence - first, "start_ns", start_ns, "end_ns", end_ns, flush=True)

    def summarize(self, report):
        rows = {s["id"]: s for s in report["scenes"]}
        valid = True
        for name, count in self.sent.items():
            extra = rows.get(name, {}).get("extra")
            if name == "typing":
                metrics = extra.get("typing") if isinstance(extra, dict) else None
                return (count == 1 and isinstance(metrics, dict) and metrics.get("edits") == 9
                        and metrics.get("submitted") is True and metrics.get("mismatches") == 0)
            metrics = extra.get("touch") if isinstance(extra, dict) else None
            if not isinstance(metrics, dict):
                metrics = {}
            print(name, "sent", count, "guest", metrics)
            if not count or not number(metrics.get("distance_pt")) or metrics["distance_pt"] == 0:
                valid = False
        return valid


def launch(guest):
    # A refusal can race a successful launch. Only a new report confirms a run.
    try:
        result = guest.rpc("apps.launch", bundle_id=BUNDLE)
        if (type(result.get("pid")) is not int or result["pid"] < 0 or
                type(result.get("frontmost_verified")) is not bool):
            raise ValueError("invalid launch response")
        print("launch pid", result["pid"], "frontmost_verified", result["frontmost_verified"], flush=True)
    except (*NETWORK, LaunchUnconfirmed) as error:
        print("launch unconfirmed, polling a new run only", error, file=sys.stderr)


def collect(args, display=None, touch=None):
    if args.out.exists() or not args.out.parent.is_dir():
        raise ValueError("choose a new --out path for this run")
    guest = Guest(args.unix, args.tcp, time.monotonic() + args.timeout)
    container = args.data_container or guest.container(args.ipa)
    path = report_path(container)
    print("data_container", container, flush=True)
    previous = None
    if args.restart:
        stopped = guest.rpc("apps.terminate", bundle_id=BUNDLE)
        if (stopped.get("killed") != BUNDLE or type(stopped.get("already_stopped")) is not bool or
                not isinstance(stopped.get("pids"), list)):
            raise ValueError("guest did not confirm SinapisBench termination")
    if args.launch or args.restart:
        previous = guest.read(path)
        if previous is not None:
            previous = validate(previous)["run_id"]
        if args.host_samples:
            # 客体确认前台前已开始写报告。独立连接轮询，避免错过首批场景，
            # 同时隔离两个连接上的 RPC 序列号，不重复发送启动请求。
            with ThreadPoolExecutor(max_workers=1) as worker:
                pending = worker.submit(launch, Guest(args.unix, args.tcp, guest.deadline))
                doc = poll_reports(args, guest, path, previous, display, touch, pending)
                pending.result()
                return doc
        launch(guest)
    return poll_reports(args, guest, path, previous, display, touch)


def poll_reports(args, guest, path, previous, display, touch, pending=None):
    last = None
    while time.monotonic() < guest.deadline:
        if pending and pending.done():
            pending.result()
            pending = None
        sampled = time.monotonic()
        try:
            doc = guest.read(path)
        except NETWORK as error:
            print("read unavailable", error, file=sys.stderr)
            doc = None
        fresh = doc is not None and validate(doc)["run_id"] != previous
        if fresh and doc != last:
            if last and doc["run_id"] != last["run_id"]:
                raise ValueError("guest switched runs while polling")
            if last and len(doc["scenes"]) < len(last["scenes"]):
                raise ValueError("scene count regressed during run")
            save(args.out, doc)
            last = doc
            print("run", doc["run_id"], "active", doc.get("active"), "scenes", len(doc["scenes"]),
                  "updated_unix_ms", doc.get("updated_unix_ms"), flush=True)
        if fresh:
            if display and "measuring" not in doc:
                raise ValueError("--capture requires SinapisBench 1.2 or later")
            active = doc.get("active")
            if (display and touch and active in TOUCH_SCENES and doc.get("measuring") is True
                    and active not in display.rows):
                # Separate F7 and control sockets allow the capture to include the drag.
                with ThreadPoolExecutor(max_workers=1) as worker:
                    sample = worker.submit(display.observe, doc, guest.deadline)
                    touch.observe(doc, guest, sampled, path)
                    if sample.result():
                        continue
            else:
                if display and display.observe(doc, guest.deadline):
                    # Confirm the scene immediately, before the next polling delay.
                    continue
                if touch:
                    touch.observe(doc, guest, sampled, path)
            if doc["complete"] or any(s.get("status") == "interrupted" for s in doc["scenes"]):
                return doc
        time.sleep(min(args.interval, max(0, guest.deadline - time.monotonic())))
    if last is None:
        raise TimeoutError("no matching report before timeout")
    print("timed out, retained partial report", args.out, file=sys.stderr)
    return last


def quality(scene):
    if scene.get("status") in ("failed", "interrupted", "insufficient"):
        return scene["status"]
    if (scene.get("status") != "ok" or
            any(type(scene.get(k)) is not int for k in ("intervals", "frames", "over_33ms", "over_100ms")) or
            any(not number(scene.get(k)) for k in ("duration_ms", "p50_ms", "p95_ms", "max_ms")) or
            not 0 <= scene["over_100ms"] <= scene["over_33ms"] <= scene["intervals"] <= scene["frames"] or
            not 0 < scene["p50_ms"] <= scene["p95_ms"] <= scene["max_ms"] or scene["duration_ms"] == 0):
        return "invalid"
    # Below 20 intervals nearest-rank p95 is the maximum.
    return "weak" if scene["intervals"] < 20 else "ok"


def cpu_summary(log, pid, windows, metrics=None):
    """Join FastQVM safe points to observed host intervals, never to the guest clock."""
    # 相邻采样由毫秒时间戳和高精度时长换算，允许 1 ms 的取整误差。
    merged = []
    for end, start, name in sorted(windows):
        if merged and merged[-1][2] == name and start <= merged[-1][0] + 1000:
            start = merged.pop()[1]
        merged.append((end, start, name))
    windows = merged
    ends = [end for end, _, _ in windows]
    stats = {name: dict(pages=Counter(), cpu=Counter(), calls=0, ns=0, code=0,
                        flush=0, invalid=0, kinds=Counter(), tlb=Counter()) for _, _, name in windows}
    previous = {}
    global_counts = {}
    # 引擎串口与诊断日志共用一个文件，只读取完整的采样行，不解析客体文本。
    pattern = re.compile(rb"fqcpu (\d+) (\d+) (\d+) ([\da-f]+)" + rb" (\d+)" * 6
                         + rb"(?: (\d+) (\d+) (\d+)(?: (\d+) (\d+) (\d+))?)?\r?\n")
    kinds = ("duplicates", "rebuilt", "temporary")
    tlb_fields = ("full", "partial", "elided")
    with log.open("rb") as stream:
        for line in stream:
            match = pattern.fullmatch(line)
            if not match or int(match[2]) != pid:
                continue
            stamp, core, pc = int(match[1]), int(match[3]), int(match[4], 16)
            i = bisect_left(ends, stamp)
            if i == len(windows) or stamp < windows[i][1]:
                continue
            row = stats[windows[i][2]]
            row["pages"][pc & ~0x3fff] += 1
            cpu, calls, ns, code, flush, invalid = map(int, match.groups()[4:10])
            detail = tuple(map(int, match.groups()[10:13])) if match[11] else None
            tlb = tuple(map(int, match.groups()[13:16])) if match[14] else None
            # 每个窗口单独差分，不跨过未标记区间。全局清空与失效计数只加一次。
            prev = previous.get(core)
            if prev and prev[0] == i:
                if cpu < prev[1] or calls < prev[2] or ns < prev[3] or code < prev[4]:
                    raise ValueError("vCPU profile counter regressed")
                row["cpu"][core] += cpu - prev[1]
                row["calls"] += calls - prev[2]
                row["ns"] += ns - prev[3]
                row["code"] += code - prev[4]
                # 旧日志没有分类列，不把缺少的计数当成零次重复翻译。
                if detail is None or prev[5] is None:
                    row["kinds"] = None
                elif row["kinds"] is not None:
                    deltas = [n - old for n, old in zip(detail, prev[5])]
                    new_keys = calls - prev[2] - sum(deltas)
                    if new_keys < 0 or min(deltas) < 0:
                        raise ValueError("inconsistent translation counts")
                    row["kinds"].update(dict(zip(kinds, deltas)))
                    row["kinds"]["new_in_epoch"] += new_keys
                # TLB counters belong to a single vCPU. Never diff across cores,
                # unobserved intervals, or samples from an older engine.
                if tlb is None or prev[6] is None:
                    row["tlb"] = None
                elif row["tlb"] is not None:
                    diff = [end - start for end, start in zip(tlb, prev[6])]
                    if min(diff) < 0:
                        raise ValueError("vCPU TLB counter regressed")
                    row["tlb"].update(dict(zip(tlb_fields, diff)))
            previous[core] = i, cpu, calls, ns, code, detail, tlb
            # 各核在全局锁外写日志，按采样时间而非文件行序取首末值。
            sample = stamp, flush, invalid
            first, last = global_counts.get(i, (sample, sample))
            global_counts[i] = min(first, sample), max(last, sample)

    for i, (first, last) in global_counts.items():
        row = stats[windows[i][2]]
        row["flush"] += (last[1] - first[1]) & 0xffffffff
        row["invalid"] += (last[2] - first[2]) & 0xffffffff

    valid = bool(stats)
    for name, row in stats.items():
        if not row["cpu"]:
            print("vcpu", name, "no matching intervals")
            valid = False
            continue
        pages = row["pages"]
        counters = dict(
            samples=pages.total(), cpu_ms={k: v / 1000 for k, v in row["cpu"].items()},
            translations=row["calls"], translation_kinds=row["kinds"],
            translation_wall_ms=round(row["ns"] / 1e6, 3),
            code_bytes=row["code"], tb_flushes=row["flush"], tb_invalidations=row["invalid"],
            tlb_flushes=row["tlb"])
        if metrics is not None:
            metrics[name]["vcpu"] = counters
        print("vcpu", name, json.dumps(dict(counters,
            hot_16k_pages=[(hex(pc), count) for pc, count in pages.most_common(5)])))
    return valid


def host_summary(report, path, cpu_log=None, metrics=None):
    """Attach PID counters only to the IPA run and scene observed by the sampler."""
    durations = {s["id"]: s["duration_ms"] for s in report["scenes"] if quality(s) == "ok"}
    groups = {name: [] for name in durations}
    windows = []
    pid = None
    last_scene = None
    with path.open(encoding="utf-8-sig") as source:
        for line in source:
            if not line.endswith("\n"):
                break  # 采集器可能仍在写入最后一个时间段。
            row = json.loads(line)
            if not isinstance(row, dict):
                raise ValueError("invalid host sample")
            last_scene = row.get("scene") if row.get("run_id") == report["run_id"] else None
            if row.get("run_id") != report["run_id"] or row.get("scene") not in groups:
                continue
            if (type(row.get("pid")) is not int or row["pid"] <= 0 or
                    any(not number(row.get(k)) for k in ("interval_ms", "rss_mib", "private_mib", "cpu_pct"))
                    or not row["interval_ms"] or not isinstance(row.get("gpu"), dict)):
                raise ValueError("invalid process counters")
            if pid is not None and pid != row["pid"]:
                raise ValueError("multiple engine PIDs in one run")
            pid = row["pid"]
            groups[row["scene"]].append(row)

    valid = bool(groups)
    for name, rows in groups.items():
        if not rows:
            print("host", name, "no matching intervals")
            valid = False
            continue
        elapsed = sum(r["interval_ms"] for r in rows)
        # 报告写入中断时，独立采样器可能一直读到同一份旧报告。
        # 仅在末段未见结束且超出整个客体测量期时排除，避免混入后续场景。
        if name == last_scene and elapsed > durations[name]:
            print("host", name, "unconfirmed end, discarded", round(elapsed), "ms")
            valid = False
            continue
        if cpu_log:
            for row in rows:
                if not number(row.get("unix_ms")):
                    raise ValueError("CPU profiles require host unix_ms timestamps")
                end = round(row["unix_ms"] * 1000)
                windows.append((end, end - round(row["interval_ms"] * 1000), name))
        cpu = sum(r["cpu_pct"] * r["interval_ms"] for r in rows) / elapsed
        counters = dict(pid=pid, samples=len(rows), observed_ms=round(elapsed), cpu_pct=round(cpu, 2),
                        peak_rss_mib=max(r["rss_mib"] for r in rows),
                        peak_private_mib=max(r["private_mib"] for r in rows))
        print("host", name, *(v for pair in counters.items() for v in pair))
        gpu = {}
        if metrics is not None:
            metrics[name]["host"] = dict(counters, gpu_peak=gpu)
        for adapter in sorted({k for r in rows for k in r["gpu"]}):
            counters = [r["gpu"][adapter] for r in rows if adapter in r["gpu"]]
            if not all(isinstance(item, dict) for item in counters):
                raise ValueError("invalid GPU counters")
            peaks = {k: max(item[k] for item in counters if number(item.get(k)))
                     for k in sorted({k for item in counters for k, v in item.items() if number(v)})}
            gpu[adapter] = peaks
            print("gpu_peak", name, adapter, json.dumps(peaks, sort_keys=True))
    if cpu_log:
        valid = cpu_summary(cpu_log, pid, windows, metrics) and valid
    return valid


def touch_metrics(scene):
    extra = scene.get("extra")
    touch = extra.get("touch") if isinstance(extra, dict) else None
    return touch if isinstance(touch, dict) else {}


def scene_metrics(scene):
    """Export only measured quantities. Idle callback cadence is not display FPS."""
    status = quality(scene)
    row = {"id": scene["id"], "status": status}
    if status not in ("ok", "weak") or not scene["intervals"]:
        return row
    row.update({key: scene[key] for key in ("intervals", "duration_ms", "p50_ms", "p95_ms", "max_ms",
                                           "over_33ms", "over_100ms")})
    row["callbacks_per_s"] = round(1000 * scene["intervals"] / scene["duration_ms"], 2)
    for key in ("over_33ms", "over_100ms"):
        row[key + "_pct"] = round(100 * scene[key] / scene["intervals"], 2)
    extra = scene.get("extra") if isinstance(scene.get("extra"), dict) else {}
    if number(scene.get("work_p95_ms")):
        row["work_p95_ms"] = scene["work_p95_ms"]
    for key in ("callback_lag_p95_ms", "main_cpu_ms", "process_cpu_ms", "rss_peak_mib", "memory_warnings"):
        if number(extra.get(key)):
            row[key] = extra[key]
    if scene.get("unit") and number(scene.get("units")):
        row["unit"] = scene["unit"]
        row["units_per_s"] = round(1000 * scene["units"] / scene["duration_ms"], 2)
    if scene["id"] in TOUCH_SCENES:
        touch = touch_metrics(scene)
        if not all(number(touch.get(k)) and touch[k] > 0 for k in ("events", "gestures", "distance_pt")):
            row["status"] = "no_motion"
        else:
            row["touch"] = {k: touch[k] for k in ("events", "gestures", "distance_pt", "moving_frames",
                            "event_lag_p95_ms", "event_lag_max_ms") if number(touch.get(k))}
    return row


def export_metrics(report):
    rows = [scene_metrics(scene) for scene in report["scenes"]]
    valid = [row for row in rows if row["status"] == "ok"]
    ranked = sorted(valid, key=lambda row: (row["over_100ms_pct"], row["over_33ms_pct"], row["p95_ms"]), reverse=True)
    return dict(schema=1, source="SinapisBench", run_id=report["run_id"], bench_version=report.get("bench_version"),
                target_hz=report.get("target_hz"), complete=report["complete"] and not report.get("active"),
                active=report.get("active"), measured=len(valid), scenes=rows,
                by_stall_rate=[row["id"] for row in ranked],
                excluded=[row["id"] for row in rows if row["status"] != "ok"])


def summarize(report, baseline=None):
    def describe(label, doc):
        start, end = doc.get("started_unix_ms"), doc.get("updated_unix_ms")
        print(label, doc["run_id"], "complete", doc["complete"], "unix_ms", start, end)
        if not (number(start) and number(end) and 0 < start <= end):
            print(label, "invalid start/update timestamps")
            return False
        for scene in doc["scenes"]:
            stamp = scene.get("started_unix_ms")
            if stamp is not None and not (number(stamp) and start <= stamp <= end):
                print(label, scene["id"], "timestamp outside run")
                return False
        return doc["complete"] and not doc.get("active") and bool(doc["scenes"])

    valid = describe("report", report)
    prior = {}
    if baseline is not None:
        prior = {s["id"]: s for s in baseline["scenes"]}
        valid = describe("baseline", baseline) and valid and report["run_id"] != baseline["run_id"]
        if report.get("target_hz") != baseline.get("target_hz"):
            print("target_hz mismatch")
            valid = False
        if report.get("bench_version") != baseline.get("bench_version"):
            print("bench_version mismatch")
            valid = False
    comparable = valid
    if not valid:
        print("Report not comparable. A/B deltas suppressed.")
    print("scene status intervals p50_ms p95_ms max_ms >33ms >100ms duration_ms work_p95_ms app_peak_MiB warnings")

    def rank(s):
        return (s["p95_ms"], s["over_100ms"], s["over_33ms"]) if quality(s) == "ok" else (-1, 0, 0)

    for scene in sorted(report["scenes"], key=rank, reverse=True):
        key, status = scene["id"], quality(scene)
        old = prior.pop(key, None)
        if status not in ("ok", "weak"):
            valid = False
            print(key, status, scene.get("detail", ""))
            continue
        extra = scene.get("extra") if isinstance(scene.get("extra"), dict) else {}
        touch = touch_metrics(scene)
        line = [key, status, scene["intervals"], *[round(scene[k], 2) for k in ("p50_ms", "p95_ms", "max_ms")],
                scene["over_33ms"], scene["over_100ms"], round(scene["duration_ms"], 2)]
        for value in (scene.get("work_p95_ms"), extra.get("rss_peak_mib"), extra.get("memory_warnings")):
            line.append(round(value, 2) if number(value) else "-")
        valid = valid and status == "ok"
        if baseline is not None:
            if comparable and status == "ok" and old and quality(old) == "ok":
                line.append(f"p95_ms delta {scene['p95_ms'] - old['p95_ms']:+.2f}")
                if number(old.get("work_p95_ms")) and number(scene.get("work_p95_ms")):
                    line.append(f"work_p95_ms delta {scene['work_p95_ms'] - old['work_p95_ms']:+.4f}")
                # 每轮时长可能因长帧而变化，按实际测量时长比较同单位吞吐。
                # 触控轮次手势数不同，移动帧数会随输入量改变，不能算作提速。
                if key in TOUCH_SCENES and (not touch.get("gestures") or
                                            touch["gestures"] != touch_metrics(old).get("gestures")):
                    line.append("unmatched gesture counts, no movement rate comparison")
                elif (scene.get("unit") and scene["unit"] == old.get("unit")
                        and number(scene.get("units")) and number(old.get("units")) and old["units"]):
                    rate = (scene["units"] / scene["duration_ms"]) / (old["units"] / old["duration_ms"])
                    line.append(f"{scene['unit']}/s delta {100 * (rate - 1):+.2f}%")
                old_extra = old.get("extra")
                if (isinstance(old_extra, dict) and number(old_extra.get("rss_peak_mib"))
                        and number(extra.get("rss_peak_mib"))):
                    line.append(f"app_peak_MiB delta {extra['rss_peak_mib'] - old_extra['rss_peak_mib']:+.2f}")
                for k in ("over_33ms", "over_100ms"):
                    delta = scene[k] / scene["intervals"] - old[k] / old["intervals"]
                    line.append(f"{k} {100 * delta:+.2f}pp")
            else:
                line.append("baseline " + (quality(old) if old else "missing") + ", no comparison")
                valid = False
        print(*line, scene.get("detail", ""))
        if status == "ok":
            # 只比较相同场景的工作单位。显示回调频率不能代表最终呈现帧率。
            metrics = {k: round(extra[k], 2) for k in ("callback_lag_p95_ms", "main_cpu_ms", "process_cpu_ms")
                       if number(extra.get(k))}
            fields = ("event_lag_p95_ms", "gestures", "events", "distance_pt", "moving_frames", "first_move_ms")
            metrics.update({k: round(touch[k], 2) for k in fields if number(touch.get(k))})
            if scene.get("unit") and number(scene.get("units")):
                metrics["unit"] = scene["unit"]
                metrics["units_per_s"] = round(1000 * scene["units"] / scene["duration_ms"], 2)
            if metrics:
                print("ipa", key, json.dumps(metrics, ensure_ascii=False, sort_keys=True))
    for key in prior:
        print(key, "missing in current report")
    return valid and not prior


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    source = parser.add_mutually_exclusive_group(required=True)
    source.add_argument("--unix", help="local vphoned Unix socket")
    source.add_argument("--tcp", help="local vphoned HTTP bridge, 127.0.0.1:PORT")
    source.add_argument("--report", type=Path, help="read a local JSON report offline")
    app = parser.add_mutually_exclusive_group()
    app.add_argument("--ipa", type=Path, help="install the local SinapisBench IPA")
    app.add_argument("--data-container", help="known guest container directory, otherwise use apps.data_dir")
    action = parser.add_mutually_exclusive_group()
    action.add_argument("--launch", action="store_true", help="launch once and wait for a fresh run_id")
    action.add_argument("--restart", action="store_true", help="stop SinapisBench first, then launch a fresh run")
    parser.add_argument("--out", type=Path, help="new local report path for live collection")
    parser.add_argument("--metrics-out", type=Path, help="write per-scene callback, work, touch and stall metrics to a new JSON file")
    parser.add_argument("--timeout", default=900, type=float, help="overall seconds")
    parser.add_argument("--interval", type=float, help="poll seconds (5, 0.65 with --capture, 0.35 with --touch-qmp)")
    inputs = parser.add_mutually_exclusive_group()
    inputs.add_argument("--touch-qmp", help="control QMP socket path or 127.0.0.1:PORT for touch scenes")
    inputs.add_argument("--typing-qmp", help="local control QMP for the native typing suite only")
    parser.add_argument("--typing-burst", action="store_true",
                        help="send the fixed typing sequence without added delays, still awaiting each QMP reply")
    parser.add_argument("--baseline", type=Path, help="prior local JSON report for A/B comparison")
    parser.add_argument("--host-samples", type=Path, help="join Windows host JSONL by IPA run and scene")
    parser.add_argument("--cpu-log", type=Path, help="FastQVM engine.log with FASTQVM_CPU_PROFILE=1")
    parser.add_argument("--capture", type=Path, help="sinapis-frame-capture for an F7 sample per scene")
    parser.add_argument("--qmp", help="local engine QMP endpoint for --capture")
    parser.add_argument("--bundle", type=Path, help="VM bundle directory for --capture")
    args = parser.parse_args(argv)
    if args.cpu_log and not args.host_samples:
        parser.error("--cpu-log requires --host-samples")
    if args.capture or args.qmp or args.bundle:
        if args.report or not (args.capture and args.qmp and args.bundle):
            parser.error("--capture, --qmp and --bundle require each other and live collection")
    if args.typing_burst and not args.typing_qmp:
        parser.error("--typing-burst requires --typing-qmp")
    input_qmp = args.touch_qmp or args.typing_qmp
    if args.report and (args.ipa or args.data_container or args.launch or args.restart or args.out or input_qmp):
        parser.error("--report cannot be combined with live collection options")
    if not args.report and not args.out:
        parser.error("live collection requires --out")
    if args.interval is None:
        args.interval = 0.35 if input_qmp else (0.65 if args.capture else 5)
    if not all(number(n) and n > 0 for n in (args.timeout, args.interval)):
        parser.error("--timeout and --interval must be positive and finite")
    try:
        if args.metrics_out:
            if args.metrics_out.exists() or not args.metrics_out.parent.is_dir() or (
                    args.out and args.out.resolve() == args.metrics_out.resolve()):
                raise ValueError("choose a new --metrics-out path separate from --out")
        baseline = validate(json.loads(args.baseline.read_bytes())) if args.baseline else None
        display = DisplaySamples(args) if args.capture else None
        touch = TouchDriver(input_qmp, typing=bool(args.typing_qmp), burst=args.typing_burst) if input_qmp else None
        if display and touch and touch_endpoint(args.qmp) == (touch.family, touch.address):
            raise ValueError("use separate capture and touch QMP sockets")
        report = validate(json.loads(args.report.read_bytes())) if args.report else collect(args, display, touch)
        valid = summarize(report, baseline)
        metrics = export_metrics(report) if args.metrics_out else None
        if args.host_samples:
            by_id = {s["id"]: s for s in metrics["scenes"]} if metrics else None
            valid = host_summary(report, args.host_samples, args.cpu_log, by_id) and valid
        if metrics:
            save(args.metrics_out, metrics)
            valid = valid and not metrics["excluded"]
        if display:
            valid = display.summarize(report) and valid
        if touch:
            valid = touch.summarize(report) and valid
        return 0 if valid else 1
    except (OSError, ValueError, http.client.HTTPException, zipfile.BadZipFile,
            plistlib.InvalidFileException, ExpatError) as error:
        print("ios-bench", error, file=sys.stderr)
        return 2
    except KeyboardInterrupt:
        return 130


if __name__ == "__main__":
    sys.exit(main())
