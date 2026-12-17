#!/usr/bin/env python3
"""Synthetic vphoned traffic and report fixtures, no guest VM required."""
import contextlib
import http.server
import importlib.util
import io
import json
from pathlib import Path
import plistlib
import socketserver
import tempfile
import threading
import time
import unittest
from unittest import mock
from urllib.parse import parse_qs, urlsplit
import zipfile


spec = importlib.util.spec_from_file_location("ios_bench", Path(__file__).with_name("ios-bench.py"))
bench = importlib.util.module_from_spec(spec)
spec.loader.exec_module(bench)
CONTAINER = "/var/mobile/Containers/Data/Application/FEDCBA98-7654-3210-ABCD-0123456789AB"
REPORT = CONTAINER + "/Documents/SinapisBench.json"


def scene(name="scroll", **changes):
    return dict(dict(id=name, status="ok", intervals=40, frames=41, duration_ms=1100, started_unix_ms=1200,
                     p50_ms=16, p95_ms=34, max_ms=110, over_33ms=3, over_100ms=1), **changes)


def report(run_id="new", complete=True, **changes):
    return dict(dict(schema=1, run_id=run_id, active="" if complete else "web", complete=complete,
                     started_unix_ms=1000, updated_unix_ms=3000, scenes=[scene()]), **changes)


class BenchTests(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.folder = Path(folder.name)
        self.out = self.folder / "result.json"

    def run_cli(self, *args):
        stream = io.StringIO()
        with contextlib.redirect_stdout(stream), contextlib.redirect_stderr(stream):
            rc = bench.main([str(a) for a in args])
        return rc, stream.getvalue()

    def serve(self, handle, unix=False):
        class Handler(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                url = urlsplit(self.path)
                path = parse_qs(url.query).get("path", [None])[0]
                data = self.rfile.read(int(self.headers.get("Content-Length", 0)))
                code, obj = handle(self.command, url.path, path, data)
                body = json.dumps(obj).encode()
                self.send_response(code)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            do_POST = do_PUT = do_GET

            def log_message(self, *args):
                pass

        if unix:
            sock = str(self.folder / "guest")
            srv = socketserver.UnixStreamServer(sock, Handler)
            args = ("--unix", sock)
        else:
            srv = http.server.HTTPServer(("127.0.0.1", 0), Handler)
            args = ("--tcp", f"127.0.0.1:{srv.server_port}")
        thread = threading.Thread(target=srv.serve_forever, args=(0.01,), daemon=True)
        thread.start()
        self.addCleanup(srv.server_close)
        self.addCleanup(thread.join, 1)
        self.addCleanup(srv.shutdown)
        return args + ("--out", self.out, "--timeout", 2, "--interval", 0.001)

    def ipa(self, name=bench.BUNDLE):
        path = self.folder / "bench.ipa"
        with zipfile.ZipFile(path, "w") as z:
            z.writestr("Payload/SinapisBench.app/Info.plist", plistlib.dumps({"CFBundleIdentifier": name}))
        return path

    def test_install_launch_and_poll_through_tcp_bridge(self):
        ipa = self.ipa()
        calls, uploads = [], []
        docs = iter([report("stale"), report("stale"), report(complete=False), report()])

        def handle(verb, url, path, data):
            if verb == "PUT":
                uploads.append((url, path, data))
                return 200, {"result": dict(path=path, size=len(data))}
            req = json.loads(data)
            method, params = req["method"], req["params"]
            calls.append((method, params))
            if method == "apps.install":
                result = dict(bundle_id=bench.BUNDLE, registration="User", containerized=True, data_container=CONTAINER)
            elif method == "apps.launch":
                result = dict(pid=123, frontmost_verified=False)
            else:
                result = dict(path=REPORT, content=json.dumps(next(docs)), encoding="utf8", truncated=False)
            return 200, dict(id=req["id"], result=result)

        rc, log = self.run_cli(*self.serve(handle), "--ipa", ipa, "--launch")
        self.assertEqual(rc, 0, log)
        self.assertNotIn("stale", log)
        self.assertIn("frontmost_verified False", log)
        self.assertEqual([c[0] for c in calls], ["apps.install", "files.read", "apps.launch"] + ["files.read"] * 3)
        self.assertEqual(calls[0][1], {"path": uploads[0][1]})
        self.assertEqual(uploads[0][0], "/v1/files/content")
        self.assertEqual(uploads[0][2], ipa.read_bytes())
        self.assertEqual(calls[2][1], {"bundle_id": bench.BUNDLE})
        self.assertTrue(all(p["path"] == REPORT for m, p in calls if m == "files.read"))
        self.assertEqual(json.loads(self.out.read_bytes()), report())

    @unittest.skipUnless(hasattr(socketserver, "UnixStreamServer"), "requires Unix sockets")
    def test_direct_unix_waits_for_first_file(self):
        paths = []

        def handle(verb, url, path, data):
            if verb == "GET":
                paths.append((url, path))
                return (404, {}) if len(paths) == 1 else (200, report())
            req = json.loads(data)
            return 200, dict(id=req["id"], result=dict(bundle_id=bench.BUNDLE, data_path=CONTAINER))

        rc, log = self.run_cli(*self.serve(handle, unix=True))
        self.assertEqual(rc, 0, log)
        self.assertEqual(paths, [("/v1/files/content", REPORT)] * 2)

    def poll(self, *args):
        return self.run_cli("--tcp", "localhost:1234", "--data-container", CONTAINER, "--out",
                            self.out, "--interval", 0.005, "--timeout", 0.05, *args)

    def test_timeout_saves_partial_after_network_failure(self):
        partial = report(complete=False)
        with mock.patch.object(bench.Guest, "read", side_effect=[partial] + [ConnectionError()] * 20):
            rc, log = self.poll()
        self.assertEqual(rc, 1, log)
        self.assertIn("retained partial", log)
        self.assertEqual(json.loads(self.out.read_bytes()), partial)

    def test_replace_retries_windows_contention_without_truncating_report(self):
        previous = report(complete=False)
        bench.save(self.out, previous)
        denied = PermissionError("sharing violation")
        denied.winerror = 5
        replace = bench.os.replace
        attempts = []

        def busy_once(source, dest):
            self.assertEqual(json.loads(self.out.read_bytes()), previous)
            attempts.append(source)
            if len(attempts) == 1:
                raise denied
            replace(source, dest)

        with mock.patch.object(bench.os, "replace", side_effect=busy_once):
            bench.save(self.out, report())
        self.assertEqual(len(attempts), 2)
        self.assertEqual(attempts[0], attempts[1])
        with mock.patch.object(bench.os, "replace", side_effect=denied), mock.patch.object(bench.time, "sleep"):
            with self.assertRaises(PermissionError):
                bench.save(self.out, report("other"))
        self.assertEqual(json.loads(self.out.read_bytes()), report())
        self.assertEqual(list(self.folder.iterdir()), [self.out])

    def test_ambiguous_launch_does_not_replay_or_accept_previous_run(self):
        with mock.patch.object(bench.Guest, "read", return_value=report("old")), \
                mock.patch.object(bench.Guest, "rpc", side_effect=TimeoutError()) as rpc:
            rc, log = self.poll("--launch")
        rpc.assert_called_once_with("apps.launch", bundle_id=bench.BUNDLE)
        self.assertEqual(rc, 2, log)
        self.assertFalse(self.out.exists())

    def test_refused_launch_polls_for_new_run_without_replaying(self):
        calls = []
        stale = report("old", complete=False, active="touch-list", measuring=True)
        docs = iter([stale, stale, report()])

        def handle(verb, url, path, data):
            req = json.loads(data)
            calls.append(req["method"])
            if req["method"] == "apps.launch":
                return 400, dict(id=req["id"], error=dict(code="failed", message="launch refused: " + bench.BUNDLE))
            content = dict(path=REPORT, content=json.dumps(next(docs)), encoding="utf8", truncated=False)
            return 200, dict(id=req["id"], result=content)

        rc, log = self.run_cli(*self.serve(handle), "--data-container", CONTAINER, "--launch")
        self.assertEqual(rc, 0, log)
        self.assertIn("launch unconfirmed", log)
        self.assertNotIn("run old", log)
        self.assertEqual(calls, ["files.read", "apps.launch", "files.read", "files.read"])
        self.assertEqual(json.loads(self.out.read_bytes()), report())

    def test_refused_launch_needs_new_run_and_verified_foreground_to_touch(self):
        addr, events = self.serve_qmp()
        active = report("old", complete=False, active="touch-list", measuring=True)
        docs = [active, active, dict(active, run_id="new")]
        responses = [{"error": {"code": "failed", "message": "launch refused: " + bench.BUNDLE}},
                     {"result": {"bundle_id": bench.BUNDLE, "verified": False}}]
        with mock.patch.object(bench.Guest, "read", side_effect=docs), \
                mock.patch.object(bench.Guest, "request", side_effect=responses) as req:
            rc, log = self.run_cli("--tcp", "127.0.0.1:1234", "--data-container", CONTAINER, "--launch",
                                   "--out", self.out, "--interval", .001, "--timeout", 10, "--touch-qmp", addr)
        self.assertEqual(rc, 2, log)
        self.assertIn("foreground not verified", log)
        self.assertEqual(json.loads(self.out.read_bytes())["run_id"], "new")
        self.assertEqual([json.loads(c.args[2])["method"] for c in req.call_args_list],
                         ["apps.launch", "apps.foreground"])
        self.assertEqual(events, [])

    def test_other_launch_errors_still_stop_immediately(self):
        for error in (dict(code="denied", message="launch refused: " + bench.BUNDLE),
                      dict(code="failed", message="launch refused: other"),
                      dict(code="failed", message="launch refused: " + bench.BUNDLE + " denied")):
            with mock.patch.object(bench.Guest, "read", return_value=None) as read, \
                    mock.patch.object(bench.Guest, "request", return_value={"error": error}):
                rc, log = self.poll("--launch")
            self.assertEqual(rc, 2, log)
            self.assertNotIn("launch unconfirmed", log)
            read.assert_called_once()
            self.assertFalse(self.out.exists())

    def test_restart_stops_only_bench_then_requests_a_new_run(self):
        acknowledgements = [dict(killed=bench.BUNDLE, already_stopped=False, pids=[42]),
                            dict(pid=43, frontmost_verified=True)]
        with mock.patch.object(bench.Guest, "read", side_effect=[report("old"), report()]), \
                mock.patch.object(bench.Guest, "rpc", side_effect=acknowledgements) as rpc:
            rc, log = self.poll("--restart")
        self.assertEqual(rc, 0, log)
        self.assertEqual(rpc.call_args_list, [mock.call(m, bundle_id=bench.BUNDLE)
                                             for m in ("apps.terminate", "apps.launch")])

    def test_host_capture_records_early_scene_while_launch_waits_for_focus(self):
        host = self.folder / "host.jsonl"
        sample = dict(run_id="new", scene="scroll", pid=42, interval_ms=500, cpu_pct=80,
                      rss_mib=256, private_mib=550, gpu={})
        host.write_text(json.dumps(sample) + "\n", encoding="utf-8")
        early = report(complete=False, active="scroll", measuring=True, scenes=[])
        saved = threading.Event()
        real_save = bench.save

        def save(path, data):
            real_save(path, data)
            if data == early:
                saved.set()

        def launch(*args, **kwargs):
            self.assertTrue(saved.wait(2))
            return dict(pid=123, frontmost_verified=True)

        with mock.patch.object(bench.Guest, "rpc", side_effect=launch) as rpc, \
                mock.patch.object(bench.Guest, "read", side_effect=[report("old"), report("old"), early, report()]), \
                mock.patch.object(bench, "save", side_effect=save):
            rc, log = self.run_cli("--tcp", "127.0.0.1:1234", "--data-container", CONTAINER, "--launch",
                                   "--host-samples", host, "--out", self.out, "--interval", .001)
        rpc.assert_called_once_with("apps.launch", bundle_id=bench.BUNDLE)
        self.assertEqual(rc, 0, log)
        self.assertNotIn("run old", log)
        self.assertIn("active scroll scenes 0", log)

    def test_interrupted_by_guest_stops_polling(self):
        interrupted = report(complete=False, active="", scenes=[scene(status="interrupted")])
        with mock.patch.object(bench.Guest, "read", return_value=interrupted) as read:
            rc, log = self.poll()
        read.assert_called_once()
        self.assertEqual(rc, 1, log)
        self.assertIn("scroll interrupted", log)
        self.assertEqual(json.loads(self.out.read_bytes()), interrupted)

    def test_interrupt_preserves_partial(self):
        with mock.patch.object(bench.Guest, "read", side_effect=[report(complete=False), KeyboardInterrupt()]):
            self.assertEqual(self.poll()[0], 130)
        self.assertFalse(json.loads(self.out.read_bytes())["complete"])

    def test_reject_traversal_and_nonloopback(self):
        for candidate in ("/tmp", CONTAINER + "/../other", CONTAINER + "/Documents", CONTAINER + "%2f.."):
            with self.assertRaises(ValueError):
                bench.report_path(candidate)
        self.assertEqual(bench.report_path("/private" + CONTAINER + "/"), "/private" + REPORT)
        with self.assertRaises(ValueError):
            bench.Guest(None, "192.0.2.1:8080", 0)

    def test_malformed_or_unrelated_ipa_is_not_uploaded(self):
        path = self.folder / "bad.ipa"
        path.write_bytes(b"not a zip")
        with mock.patch.object(bench.Guest, "request") as request:
            for invalid in (path, self.ipa("com.example.Other")):
                rc, log = self.run_cli("--tcp", "localhost:1234", "--ipa", invalid, "--out", self.out)
                self.assertEqual(rc, 2, log)
            request.assert_not_called()

    def test_reject_bad_receipt_and_rpc_errors(self):
        guest = bench.Guest(None, "localhost:1234", 0)
        with mock.patch.object(guest, "request", return_value={"result": {"path": REPORT, "size": 0}}) as send:
            with self.assertRaisesRegex(ValueError, "receipt"):
                guest.container(self.ipa())
            self.assertEqual(send.call_count, 1)
        with mock.patch.object(guest, "request", return_value={"error": {"code": "not_found"}}):
            self.assertIsNone(guest.read(REPORT))
        for reply in ({"id": 99, "result": {}}, {"error": "denied"}, {"error": "method not found"},
                      {"result": {"truncated": True}}):
            with mock.patch.object(guest, "request", return_value=reply), self.assertRaises(ValueError):
                guest.read(REPORT)

    def sample(self, docs, capture):
        tool = self.folder / "capture"
        tool.touch()
        with mock.patch.object(bench.Guest, "read", side_effect=docs), \
                mock.patch.object(bench.subprocess, "run", side_effect=capture) as call:
            rc, log = self.run_cli("--tcp", "127.0.0.1:1234", "--data-container", CONTAINER,
                                   "--out", self.out, "--interval", .001, "--timeout", 15,
                                   "--capture", tool, "--qmp", "tcp://127.0.0.1:40091", "--bundle", self.folder)
        return rc, log, call.call_count

    @staticmethod
    def capture(command, **options):
        folder = Path(command[command.index("-output") + 1])
        folder.mkdir()
        (folder / "frame.png").write_bytes(b"private")
        (folder / "capture.json").write_text(json.dumps({
            "sampling": {"complete": True, "observed_seconds": 2,
                         "observed_content_changes_per_second": 12.0,
                         "content_intervals": {"p95_ms": 98}, "sequence_gaps": 1}
        }))

    def test_display_only_samples_measuring_phase_and_confirms_identical_report(self):
        loading = report(complete=False, scenes=[], measuring=False)
        active = dict(loading, measuring=True)
        done = report(measuring=False, scenes=[scene("web")])
        rc, log, calls = self.sample([loading, loading, active, active, active, done], self.capture)
        self.assertEqual((rc, calls), (0, 1), log)
        self.assertIn("F7 web rgb_changes_per_s 12.0 p95_ms 98 gaps 1", log)
        self.assertEqual(json.loads(self.out.read_bytes()), done)
        data = json.loads((self.folder / "result.json.f7.json").read_bytes())
        self.assertEqual(data["run_id"], done["run_id"])
        self.assertEqual(data["scenes"]["web"]["status"], "ok")
        self.assertFalse(list(self.folder.rglob("*.png")))

    def test_display_crossing_scene_boundary_is_not_attributed(self):
        rc, log, calls = self.sample([report(complete=False, measuring=True, scenes=[]),
                                      report(measuring=False, scenes=[scene("web")])], self.capture)
        self.assertEqual((rc, calls), (1, 1))
        self.assertIn("F7 web crossed_boundary", log)
        self.assertNotIn("rgb_changes_per_s", log)

    def test_display_failure_preserves_guest_report(self):
        active = report(complete=False, scenes=[], measuring=True)
        done = report(measuring=False, scenes=[scene("web")])
        rc, log, calls = self.sample([active, active, done], OSError("display busy"))
        self.assertEqual((rc, calls), (1, 1))
        self.assertIn("F7 web capture_failed", log)
        self.assertEqual(json.loads(self.out.read_bytes()), done)

    def test_display_requires_ready_marker(self):
        rc, log, calls = self.sample([report(complete=False)], self.capture)
        self.assertEqual((rc, calls), (2, 0))
        self.assertIn("requires SinapisBench 1.2", log)

    def serve_qmp(self, unix=False):
        events = []

        class QMP(socketserver.StreamRequestHandler):
            def handle(self):
                self.wfile.write(b'{"QMP":{}}\n')
                for line in self.rfile:
                    req = json.loads(line)
                    if req["execute"] == "input-send-event":
                        events.append(req["arguments"]["events"])
                    elif req["execute"] != "qmp_capabilities":
                        raise ValueError(req)
                    reply = {"id": req["id"], "return": {}}
                    self.wfile.write(b'{"event":"RESUME"}\n' + json.dumps(reply).encode() + b"\n")

        if unix:
            addr = str(self.folder / "ctl")
            server = socketserver.UnixStreamServer(addr, QMP)
        else:
            server = socketserver.TCPServer(("127.0.0.1", 0), QMP)
            addr = "127.0.0.1:" + str(server.server_address[1])
        thread = threading.Thread(target=server.serve_forever, args=(.01,), daemon=True)
        thread.start()
        self.addCleanup(server.server_close)
        self.addCleanup(thread.join, 1)
        self.addCleanup(server.shutdown)
        return addr, events

    def test_touch_loopback_drives_only_measured_scenes(self):
        addr, events = self.serve_qmp()
        docs, rows = [], []
        for name in bench.TOUCH_SCENES:
            doc = report(complete=False, active=name, measuring=True, scenes=rows[:])
            docs.extend([dict(doc, measuring=False), doc])
            rows.append(scene(name, extra={"touch": {"distance_pt": 110}}))
        docs.append(report(scenes=rows, measuring=False))
        with mock.patch.object(bench.Guest, "read", side_effect=docs), \
                mock.patch.object(bench.Guest, "rpc", return_value={"bundle_id": bench.BUNDLE, "verified": True}) as rpc:
            rc, log = self.run_cli("--tcp", "127.0.0.1:1234", "--data-container", CONTAINER,
                                   "--out", self.out, "--interval", .001, "--timeout", 10,
                                   "--touch-qmp", addr)
        self.assertEqual(rc, 0, log)
        self.assertEqual(rpc.call_args_list, [mock.call("apps.foreground", timeout=10)] * 3)
        self.assertEqual(log.count("foreground_ms"), 3)
        self.assertEqual(log.count("qmp_events"), 3)
        buttons = [e[2]["data"]["down"] for e in events if len(e) == 3]
        self.assertEqual(buttons, [True, False] * 3)
        self.assertTrue(all(e[0]["data"]["axis"] == "x" and e[1]["data"]["axis"] == "y" for e in events))

    def test_typing_needs_focus_and_exact_edits(self):
        addr, events = self.serve_qmp()
        driver = bench.TouchDriver(addr, typing=True)
        doc = report(complete=False, active="typing", measuring=True, scenes=[])
        guest = mock.Mock(deadline=time.monotonic()+10)
        guest.rpc.return_value = {"bundle_id": "other", "verified": True}
        with self.assertRaisesRegex(ValueError, "foreground"):
            driver.observe(doc, guest, time.monotonic())
        self.assertEqual(events, [])
        guest.rpc.return_value = {"bundle_id": bench.BUNDLE, "verified": True}
        with mock.patch.object(bench.time, "sleep") as pause, contextlib.redirect_stdout(io.StringIO()):
            for _ in range(2):
                driver.observe(doc, guest, time.monotonic())
        self.assertEqual(pause.call_args_list, [mock.call(.035), mock.call(.115)] * 10)
        actual = [(e[0]["data"]["key"]["data"], e[0]["data"]["down"]) for e in events]
        codes = (*"fastx", "backspace", *"qvm", "ret")
        self.assertEqual(actual, [(code, down) for code in codes for down in (True, False)])
        row = dict(edits=9, submitted=True, mismatches=0)
        result = report(scenes=[scene("typing", extra={"typing": row})])
        self.assertTrue(driver.summarize(result))
        row["mismatches"] = 1
        self.assertFalse(driver.summarize(result))

    def test_typing_burst_keeps_all_key_transitions_and_only_sends_once(self):
        addr, events = self.serve_qmp()
        driver = bench.TouchDriver(addr, typing=True, burst=True)
        doc = report(complete=False, active="typing", measuring=True, scenes=[])
        guest = mock.Mock(deadline=time.monotonic()+10)
        guest.rpc.return_value = {"bundle_id": bench.BUNDLE, "verified": True}
        with mock.patch.object(bench.time, "sleep") as pause, contextlib.redirect_stdout(io.StringIO()):
            driver.observe(dict(doc, measuring=False), guest, time.monotonic())
            self.assertEqual(events, [])
            for _ in range(2):
                driver.observe(doc, guest, time.monotonic())
            pause.assert_not_called()
        guest.rpc.assert_called_once_with("apps.foreground", timeout=10)
        self.assertEqual([(e[0]["data"]["key"]["data"], e[0]["data"]["down"]) for e in events],
                         [(key, down) for key in (*"fastx", "backspace", *"qvm", "ret") for down in (True, False)])

    def test_typing_burst_requires_typing_qmp(self):
        with self.assertRaises(SystemExit) as err:
            self.run_cli("--tcp", "localhost:1234", "--out", self.out, "--typing-burst")
        self.assertEqual(err.exception.code, 2)
        self.assertFalse(self.out.exists())

    def test_slow_foreground_rechecks_the_same_live_touch_scene(self):
        addr, _ = self.serve_qmp()
        touch = bench.TouchDriver(addr)
        guest = mock.Mock(deadline=time.monotonic() + 30)
        guest.rpc.return_value = {"bundle_id": bench.BUNDLE, "verified": True}
        doc = report(complete=False, active="touch-list", measuring=True, scenes=[])
        guest.read.side_effect = [dict(doc, run_id="other"), dict(doc, active="touch-pages"),
                                  dict(doc, measuring=False), doc]
        with mock.patch.object(bench.Tablet, "swipe") as swipe, contextlib.redirect_stdout(io.StringIO()):
            for _ in range(4):
                touch.observe(doc, guest, time.monotonic() - 3, REPORT)
        swipe.assert_called_once_with("touch-list", 0, .61)

    @unittest.skipUnless(hasattr(socketserver, "UnixStreamServer"), "requires Unix sockets")
    def test_no_touch_if_stale_or_unverified_or_other_app(self):
        addr, events = self.serve_qmp(unix=True)
        touch = bench.TouchDriver(addr)
        guest = mock.Mock(deadline=time.monotonic() + 10)
        doc = report(complete=False, measuring=True, active="touch-drag")
        for front in [{"bundle_id": "other", "verified": True}, {"bundle_id": bench.BUNDLE, "verified": False}]:
            guest.rpc.return_value = front
            with self.assertRaisesRegex(ValueError, "foreground"):
                touch.observe(doc, guest, time.monotonic())
        guest.rpc.return_value = {"bundle_id": bench.BUNDLE, "verified": True}
        with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
            touch.observe(doc, guest, time.monotonic() - 4)
            guest.rpc.side_effect = TimeoutError()
            touch.observe(doc, guest, time.monotonic())
        self.assertEqual(events, [])

    def test_simultaneous_f7_uses_separate_socket_and_brackets_motion(self):
        tool = self.folder / "capture"
        tool.touch()
        docs, rows = [], []
        for name in bench.TOUCH_SCENES:
            doc = report(complete=False, active=name, measuring=True, scenes=rows[:])
            docs.extend([doc, doc])
            rows.append(scene(name, extra={"touch": {"distance_pt": 110}}))
        docs.append(report(scenes=rows, measuring=False))
        started = threading.Event()
        moved = threading.Event()

        def capture(command, **options):
            started.set()
            self.assertTrue(moved.wait(1))
            self.capture(command)

        def swipe(tablet, scene, index, duration):
            self.assertTrue(started.wait(1))
            moved.set()

        addr, _ = self.serve_qmp()
        with mock.patch.object(bench.Guest, "read", side_effect=docs), \
                mock.patch.object(bench.Guest, "rpc", return_value={"bundle_id": bench.BUNDLE, "verified": True}), \
                mock.patch.object(bench.Tablet, "swipe", swipe), \
                mock.patch.object(bench.subprocess, "run", side_effect=capture):
            rc, log = self.run_cli("--tcp", "127.0.0.1:1234", "--data-container", CONTAINER,
                                   "--out", self.out, "--interval", .001, "--timeout", 20,
                                   "--touch-qmp", addr, "--capture", tool, "--qmp", "localhost:40091",
                                   "--bundle", self.folder)
        self.assertEqual(rc, 0, log)
        self.assertIn("F7 touch-drag rgb_changes_per_s", log)

    def test_missing_motion_rejects_touch_result(self):
        touch = bench.TouchDriver("127.0.0.1:4444")
        touch.sent = dict.fromkeys(bench.TOUCH_SCENES, 2)
        rows = [scene(name, extra={"touch": {"distance_pt": 110}}) for name in bench.TOUCH_SCENES]
        rows[-1]["extra"]["touch"]["distance_pt"] = 0
        with contextlib.redirect_stdout(io.StringIO()):
            self.assertFalse(touch.summarize(report(scenes=rows)))

    def test_touch_release_after_interrupted_move(self):
        tablet = object.__new__(bench.Tablet)
        tablet.point = mock.Mock(side_effect=[None, KeyboardInterrupt(), None])
        with self.assertRaises(KeyboardInterrupt):
            tablet.swipe("touch-pages", 0, .001)
        self.assertEqual([call.args[1] for call in tablet.point.call_args_list], [True, None, False])

    def test_touch_direction_bounds_and_loopback_only(self):
        for name in bench.TOUCH_SCENES:
            for index in range(4):
                points = [bench.position(name, index, i/100) for i in range(101)]
                self.assertTrue(all(.18 <= x <= .82 and .31 <= y <= .72 for x, y in points))
                if name == "touch-drag":
                    self.assertEqual(points[0], (.5, .5))
                    self.assertGreater(max(y for _, y in points), .65)
                else:
                    axis = int(name == "touch-list")
                    self.assertEqual(points[0][axis] > points[-1][axis], index % 2 == 0)
        for value in ("tcp://192.0.2.1:4444", "host:34", "127.0.0.1:65536", "localhost:0", "unix:"):
            with self.assertRaises(ValueError):
                bench.touch_endpoint(value)

    def test_offline_metrics_preserve_failures_and_rank_only_measured_scenes(self):
        metrics = self.folder / "metrics.json"
        self.out.write_text(json.dumps(report(scenes=[
            scene("pages", over_100ms=0), scene("inertia", work_p95_ms=45),
            scene("touch-pages", extra={"touch": {"gestures": 2, "events": 40, "distance_pt": 708, "event_lag_p95_ms": 18}}),
            scene("touch-list", extra={"touch": {"events": 0, "event_lag_p95_ms": 0}}),
            scene("camera", status="failed"), scene("short", intervals=8)])))
        rc, _ = self.run_cli("--report", self.out, "--metrics-out", metrics)
        self.assertEqual(rc, 1)
        result = json.loads(metrics.read_bytes())
        self.assertEqual(result["by_stall_rate"], ["inertia", "touch-pages", "pages"])
        self.assertEqual(result["excluded"], ["touch-list", "camera", "short"])
        self.assertEqual(result["scenes"][1]["over_100ms_pct"], 2.5)
        self.assertEqual(result["scenes"][2]["touch"]["event_lag_p95_ms"], 18)
        self.assertNotIn("touch", result["scenes"][3])
        self.assertNotIn("p95_ms", result["scenes"][4])
        self.assertEqual(self.run_cli("--report", self.out, "--metrics-out", self.out)[0], 2)

    def test_offline_rank_and_deltas(self):
        base = self.folder / "base.json"
        older = scene(p95_ms=50, over_100ms=2, extra={"rss_peak_mib": 60},
                      units=100, unit="updates", duration_ms=1000, work_p95_ms=12)
        base.write_text(json.dumps(report("base", scenes=[older, scene("io")])))
        current = scene(extra={"rss_peak_mib": 50}, units=132, unit="updates",
                        duration_ms=1100, work_p95_ms=10)
        self.out.write_text(json.dumps(report(scenes=[current, scene("io", p95_ms=90)])))
        rc, log = self.run_cli("--report", self.out, "--baseline", base)
        self.assertEqual(rc, 0, log)
        self.assertLess(log.index("io ok"), log.index("scroll ok"))
        self.assertIn("p95_ms delta -16.00", log)
        self.assertIn("over_100ms -2.50pp", log)
        self.assertIn("app_peak_MiB delta -10.00", log)
        self.assertIn("updates/s delta +20.00%", log)
        self.assertIn("work_p95_ms delta -2.00", log)
        for change in ({"unit": "images"}, {"units": 0}):
            other = dict(older, **change)
            base.write_text(json.dumps(report("base", scenes=[other, scene("io")])), encoding="utf-8")
            rc, log = self.run_cli("--report", self.out, "--baseline", base)
            self.assertEqual(rc, 0, log)
            self.assertNotIn("/s delta", log)

    def test_more_gestures_are_not_reported_as_faster_motion(self):
        base = self.folder / "touch-base.json"
        before = scene("touch-drag", units=50, unit="moving_frames", extra={"touch": {"gestures": 1}})
        after = dict(before, units=100, extra={"touch": {"gestures": 2}})
        base.write_text(json.dumps(report("base", scenes=[before])), encoding="utf-8")
        self.out.write_text(json.dumps(report(scenes=[after])), encoding="utf-8")
        rc, log = self.run_cli("--report", self.out, "--baseline", base)
        self.assertEqual(rc, 0, log)
        self.assertIn("unmatched gesture counts", log)
        self.assertNotIn("moving_frames/s delta", log)

    def test_host_summary_excludes_boot_other_runs_and_partial_rows(self):
        host = self.folder / "host.jsonl"
        sample = dict(run_id="new", scene="scroll", pid=123, interval_ms=1000, cpu_pct=100,
                      rss_mib=512, private_mib=900, gpu={"card": {"3d_pct": 12}})
        rows = [dict(sample, scene=None, private_mib=9999), dict(sample, run_id="other", rss_mib=9999),
                sample, dict(sample, interval_ms=500, cpu_pct=70, gpu={}), dict(sample, scene=None)]
        host.write_text("".join(json.dumps(row) + "\n" for row in rows) + '{"pid":', encoding="utf-8")
        self.out.write_text(json.dumps(report()), encoding="utf-8")
        rc, log = self.run_cli("--report", self.out, "--host-samples", host)
        self.assertEqual(rc, 0, log)
        self.assertIn("cpu_pct 90.0 peak_rss_mib 512 peak_private_mib 900", log)
        self.assertIn('gpu_peak scroll card {"3d_pct": 12}', log)
        host.write_text("".join(json.dumps(row) + "\n" for row in rows[:-1]), encoding="utf-8")
        rc, log = self.run_cli("--report", self.out, "--host-samples", host)
        self.assertEqual(rc, 1, log)
        self.assertIn("unconfirmed end, discarded", log)
        self.assertNotIn("peak_private_mib", log)
        self.out.write_text(json.dumps(report("missing")), encoding="utf-8")
        rc, log = self.run_cli("--report", self.out, "--host-samples", host)
        self.assertEqual(rc, 1, log)
        self.assertIn("no matching intervals", log)

    def test_profile_aligns_per_core_and_global_counters_with_measured_intervals(self):
        host = self.folder / "host.jsonl"
        engine = self.folder / "engine.log"
        row = dict(run_id="new", scene="scroll", pid=42, interval_ms=1000, cpu_pct=120,
                   rss_mib=512, private_mib=900, gpu={})
        rows = [dict(row, unix_ms=t) for t in (2000, 3000, 6000)]
        rows.append(dict(row, unix_ms=7000, scene=None))
        host.write_text("".join(json.dumps(r) + "\n" for r in rows), encoding="utf-8")
        self.out.write_text(json.dumps(report()), encoding="utf-8")
        # CPU 1 的较早记录晚于 CPU 0 写入，间隔内的全局失效只能统计一次。
        engine.write_bytes(
            b"guest boot\n"
            b"fqcpu 1200000 42 0 4100 100 2 100000 50 1 5\r\n"
            b"fqcpu 1400000 42 1 4200 1000 5 200000 80 1 5\n"
            b"fqcpu 2100000 42 0 4300 10100 6 400000 250 2 9\n"
            b"fqcpu 2000000 42 1 4500 9000 7 400000 180 1 7\n"
            b"fqcpu 2300000 99 0 8000 70000 77 500000 300 2 9\n"
            b"fqcpu 4500000 42 0 8000 70000 80 500000 300 2 9\n"
            b"fqcpu 5200000 42 0 8000 90000 90 900000 600 3 15\n"
            b"fqcpu 5400000 42 0 8000 93000 91 1000000 620 3 15\n"
            b"fqcpu 5500000 42")
        rc, log = self.run_cli("--report", self.out, "--host-samples", host, "--cpu-log", engine)
        self.assertEqual(rc, 0, log)
        stats = json.loads(log.split("vcpu scroll ")[1].splitlines()[0])
        self.assertEqual(stats["samples"], 6)
        self.assertEqual(stats["cpu_ms"], {"0": 13, "1": 8})
        self.assertEqual(stats["translations"], 7)
        self.assertIsNone(stats["translation_kinds"])
        self.assertIsNone(stats["tlb_flushes"])
        self.assertEqual(stats["translation_wall_ms"], .6)
        self.assertEqual(stats["code_bytes"], 320)
        self.assertEqual(stats["tb_flushes"], 1)
        self.assertEqual(stats["tb_invalidations"], 4)
        self.assertEqual(stats["hot_16k_pages"], [["0x4000", 4], ["0x8000", 2]])
        engine.write_bytes(
            b"fqcpu 1200000 42 0 4100 100 12 100000 50 1 5 1 2 1 0 110 300\n"
            b"fqcpu 1300000 42 1 4200 100 30 200000 50 1 5 0 1 0 1 3 10\n"
            b"fqcpu 1700000 42 1 4200 200 34 300000 60 2 7 0 3 0 1 8 19\n"
            b"fqcpu 1800000 42 0 4100 300 17 400000 90 2 8 2 3 2 1 114 307\n")
        metrics = self.folder / "joined.json"
        rc, log = self.run_cli("--report", self.out, "--host-samples", host, "--cpu-log", engine,
                               "--metrics-out", metrics)
        self.assertEqual(rc, 0, log)
        stats = json.loads(log.split("vcpu scroll ")[1].splitlines()[0])
        joined = json.loads(metrics.read_bytes())["scenes"][0]
        self.assertEqual(joined["host"]["observed_ms"], 3000)
        self.assertEqual(joined["vcpu"]["tlb_flushes"], stats["tlb_flushes"])
        self.assertNotIn("hot_16k_pages", joined["vcpu"])
        self.assertEqual(stats["translations"], 9)
        self.assertEqual(stats["tlb_flushes"], {"full": 1, "partial": 9, "elided": 16})
        self.assertEqual(stats["translation_kinds"],
                         dict(duplicates=1, rebuilt=3, temporary=1, new_in_epoch=4))
        engine.write_bytes(b"no profile\n")
        rc, log = self.run_cli("--report", self.out, "--host-samples", host, "--cpu-log", engine)
        self.assertEqual(rc, 1, log)
        self.assertIn("vcpu scroll no matching intervals", log)

    def test_failures_weak_samples_and_incomplete_runs(self):
        baseline = self.folder / "base.json"
        baseline.write_text(json.dumps(report("base")))
        for bad in (report(scenes=[scene(status="failed")]), report(scenes=[scene(intervals=8)]),
                    report(scenes=[scene(p95_ms=-1)]), report(scenes=[]), report(complete=False),
                    report(updated_unix_ms=999), report("base"), report(scenes=[scene(started_unix_ms=900)]),
                    report(target_hz=120), report(bench_version="1.4")):
            self.out.write_text(json.dumps(bad))
            rc, log = self.run_cli("--report", self.out, "--baseline", baseline)
            self.assertEqual(rc, 1, log)
            self.assertNotIn("p95_ms delta", log)
        with self.assertRaises(ValueError):
            bench.validate(report(scenes=[scene(), scene()]))


if __name__ == "__main__":
    unittest.main()
