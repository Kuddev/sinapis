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

    def test_ambiguous_launch_does_not_replay_or_accept_previous_run(self):
        with mock.patch.object(bench.Guest, "read", return_value=report("old")), \
                mock.patch.object(bench.Guest, "rpc", side_effect=TimeoutError()) as rpc:
            rc, log = self.poll("--launch")
        rpc.assert_called_once_with("apps.launch", bundle_id=bench.BUNDLE)
        self.assertEqual(rc, 2, log)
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

    def test_offline_rank_and_deltas(self):
        base = self.folder / "base.json"
        older = scene(p95_ms=50, over_100ms=2, extra={"rss_peak_mib": 60})
        base.write_text(json.dumps(report("base", scenes=[older, scene("io")])))
        current = scene(extra={"rss_peak_mib": 50})
        self.out.write_text(json.dumps(report(scenes=[current, scene("io", p95_ms=90)])))
        rc, log = self.run_cli("--report", self.out, "--baseline", base)
        self.assertEqual(rc, 0, log)
        self.assertLess(log.index("io ok"), log.index("scroll ok"))
        self.assertIn("p95_ms delta -16.00", log)
        self.assertIn("over_100ms -2.50pp", log)
        self.assertIn("app_peak_MiB delta -10.00", log)

    def test_failures_weak_samples_and_incomplete_runs(self):
        baseline = self.folder / "base.json"
        baseline.write_text(json.dumps(report("base")))
        for bad in (report(scenes=[scene(status="failed")]), report(scenes=[scene(intervals=8)]),
                    report(scenes=[scene(p95_ms=-1)]), report(scenes=[]), report(complete=False),
                    report(updated_unix_ms=999), report("base"), report(scenes=[scene(started_unix_ms=900)]),
                    report(target_hz=120)):
            self.out.write_text(json.dumps(bad))
            rc, log = self.run_cli("--report", self.out, "--baseline", baseline)
            self.assertEqual(rc, 1, log)
            self.assertNotIn("p95_ms delta", log)
        with self.assertRaises(ValueError):
            bench.validate(report(scenes=[scene(), scene()]))


if __name__ == "__main__":
    unittest.main()
