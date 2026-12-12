import argparse
import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

import accept_native as acceptance


class FakeRecorder:
    def __init__(self, root, replies):
        self.evidence = root
        self.replies = replies
        self.report = {}
        self.calls = []

    def run(self, name, args, timeout):
        self.calls.append((name, args, timeout))
        if name == "screenshot":
            Path(args[args.index("--output") + 1]).write_bytes(b"\xff\xd8authored image fixture\xff\xd9")
        return self.replies[name]


class AcceptanceTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name).resolve()
        self.task = "0123456789abcdef0123456789abcdef"

    def resume_args(self):
        return argparse.Namespace(task=self.task, control_dir=self.root / "control",
                                  restore_directory=self.root / "SSH_Restore", host_key_file=self.root / "host.pub",
                                  password_file=self.root / "password", payload_manifest=self.root / "payload.json", timeout=10,
                                  resume_only=False)

    def resume_replies(self, state="completed"):
        steps = [{"id": name, "state": "completed"} for name in
                 ["engine", "firmware", "components", "verify", "firmware.build", "restore", "install", "boot", "setup"]]
        return {"attach-install": {"task": {"id": self.task, "state": "waiting"}},
                "resume": {"task": {"id": self.task, "state": state, "steps": steps}}}

    def test_resume_binds_paths_without_copying_password_or_recreating_vm(self):
        args = self.resume_args()
        args.password_file.write_text("private fixture password", encoding="utf-8")
        recorder = FakeRecorder(self.root, self.resume_replies())
        acceptance.resume_install(args, recorder)
        saved = json.loads((self.root / "install-inputs.json").read_text(encoding="utf-8"))
        self.assertEqual(saved["password_file"], str(args.password_file))
        self.assertNotIn("private fixture password", json.dumps(saved))
        self.assertEqual([call[0] for call in recorder.calls], ["attach-install", "resume"])
        self.assertEqual(recorder.report["task"]["state"], "completed")
        self.assertIn(str(args.control_dir), recorder.calls[0][1])

    def test_resume_after_install_continues_boot_without_rebinding(self):
        args = self.resume_args()
        args.resume_only = True
        recorder = FakeRecorder(self.root, {"resume": self.resume_replies()["resume"]})
        acceptance.resume_install(args, recorder)
        self.assertEqual([call[0] for call in recorder.calls], ["resume"])
        self.assertIn("--wait", recorder.calls[0][1])
        self.assertEqual(recorder.report["task"]["state"], "completed")
        self.assertFalse((self.root / "install-inputs.json").exists())

    def test_cold_requires_clean_directories_and_remote_sources(self):
        evidence = self.root / "evidence"
        inputs = self.root / "inputs.json"
        control = self.root / "control"
        vm = self.root / "VM"
        argv = ["cold", "--cli", sys.executable, "--control-dir", str(control), "--version", "26.6.2",
                "--vm-directory", str(vm), "--evidence", str(evidence)]
        for bad in ({"iphone": {"path": "existing.ipsw"}}, {"prepared_restore": "existing"},
                    {"iphone": {"url": "https://example.com"}, "cloudos": {"directory": "existing"}}):
            inputs.write_text(json.dumps(bad), encoding="utf-8")
            with self.assertRaises(acceptance.AcceptanceError):
                acceptance.main(argv + ["--inputs", str(inputs)])
        for path in (control, vm):
            path.mkdir()
            with self.assertRaises(acceptance.AcceptanceError):
                acceptance.main(argv)
            path.rmdir()
        self.assertFalse(evidence.exists())

    def test_cold_waits_for_setup_unlock_and_independent_home_confirmation(self):
        for verified in (True, False):
            with self.subTest(verified=verified), tempfile.TemporaryDirectory(dir=self.root) as evidence:
                args = self.verify_args()
                args.control_dir = Path(evidence) / "control"
                args.version, args.inputs = "26.6.2", None
                replies = self.verify_replies()
                replies["provision"] = self.resume_replies()["resume"]
                replies["provision"]["task"]["steps"][1]["seconds"] = 7.25
                replies["home-foreground"] = {"verified": verified, "bundle_id": "com.apple.springboard", "pid": 1}
                recorder = FakeRecorder(Path(evidence), replies)
                if verified:
                    acceptance.cold_start(args, recorder)
                    self.assertGreaterEqual(recorder.report["to_confirmed_home_seconds"], recorder.report["to_unlock_seconds"])
                else:
                    with self.assertRaises(acceptance.AcceptanceError):
                        acceptance.cold_start(args, recorder)
                    self.assertNotIn("to_confirmed_home_seconds", recorder.report)
                self.assertIn("--wait", recorder.calls[0][1])
                self.assertEqual(recorder.report["task"]["steps"][1]["seconds"], 7.25)
                self.assertTrue((Path(evidence) / "home.jpg").exists())
                self.assertEqual([call[0] for call in recorder.calls],
                                 ["provision", "vm-list", "health", "unlock", "screenshot", "home-foreground"])

    def test_resume_argument_validation_precedes_evidence_creation(self):
        evidence = self.root / "evidence"
        argv = ["resume", "--cli", sys.executable, "--control-dir", str(self.root / "control"),
                "--evidence", str(evidence), "--task", self.task]
        for extra in ([], ["--resume-only", "--password-file", str(self.root / "password")]):
            with self.subTest(extra=extra), self.assertRaises(acceptance.AcceptanceError):
                acceptance.main(argv + extra)
            self.assertFalse(evidence.exists())
        with patch.object(acceptance.Recorder, "run", return_value=self.resume_replies()["resume"]) as run:
            self.assertEqual(acceptance.main(argv + ["--resume-only"]), 0)
        self.assertEqual(run.call_count, 1)
        self.assertEqual(run.call_args.args[0], "resume")

    def test_successful_process_exit_does_not_accept_waiting_or_incomplete_task(self):
        for mode in ("waiting", "failed", "missing boot", "malformed"):
            with self.subTest(mode=mode), tempfile.TemporaryDirectory(dir=self.root) as evidence:
                replies = self.resume_replies(mode if mode in ("waiting", "failed") else "completed")
                if mode == "missing boot":
                    replies["resume"]["task"]["steps"] = replies["resume"]["task"]["steps"][:-2]
                if mode == "malformed":
                    replies["resume"]["task"]["steps"] = None
                recorder = FakeRecorder(Path(evidence), replies)
                with self.assertRaises(acceptance.AcceptanceError):
                    acceptance.resume_install(self.resume_args(), recorder)

    def verify_args(self):
        return argparse.Namespace(control_dir=self.root / "control", vm_directory=self.root / "VM",
                                  ipa=self.root / "Hello.ipa", bundle_id="dev.sinapis.hello", timeout=10, sample_seconds=0)

    def verify_replies(self):
        return {"vm-list": [{"id": "vm-id", "directory": str(self.root / "VM"), "state": "running", "engine": "sinapis-ios", "endpoint": "http://127.0.0.1:31339"}],
                "health": {"status": "ok"}, "unlock": {"locked": False}, "ipa-inspect": {"bundle_id": "dev.sinapis.hello"},
                "ipa-install": {"bundle_id": "dev.sinapis.hello", "installed": True, "launched": True, "frontmost": True},
                "foreground": {"bundle_id": "dev.sinapis.hello", "verified": True, "pid": 21},
                "screenshot": {}, "logs": {"entries": []}}

    def test_verify_collects_separate_install_launch_foreground_and_screenshot(self):
        recorder = FakeRecorder(self.root, self.verify_replies())
        acceptance.verify_guest(self.verify_args(), recorder)
        self.assertEqual([call[0] for call in recorder.calls], ["vm-list", "health", "unlock", "ipa-inspect", "ipa-install", "foreground", "screenshot", "logs"])
        self.assertTrue(recorder.report["unlocked"])
        self.assertTrue(recorder.report["ipa"]["frontmost"])
        self.assertLess(recorder.report["screenshot"]["bytes"], 1_048_576)
        self.assertEqual(len(recorder.report["screenshot"]["sha256"]), 64)
        self.assertTrue(recorder.report["manual_checks"])

    def sampling_fixture(self):
        args = self.verify_args()
        args.bundle_id = "com.example.game"
        args.sample_seconds = 30
        replies = self.verify_replies()
        for key in ("ipa-inspect", "ipa-install", "foreground"):
            replies[key]["bundle_id"] = args.bundle_id
        replies["ipa-inspect"].update(executable="GameBinary", name="Game Title", version="1.2")
        replies["foreground-after"] = dict(replies["foreground"])
        replies["display-stats"] = {"vm_id": "vm-id", "frames": 1801, "sample_seconds": 30, "delivered_fps": 60}
        for phase in ("before", "after"):
            replies["crashes-" + phase] = {"count": 1, "truncated": False, "crashes": [{"path": "/old.ips"}]}
        return args, FakeRecorder(self.root, replies)

    def test_sampling_logs_selected_executable_and_ignores_existing_crashes(self):
        args, recorder = self.sampling_fixture()
        acceptance.verify_guest(args, recorder)
        self.assertIn("--process=GameBinary", recorder.calls[-1][1])
        self.assertEqual(recorder.report["screenshot"]["path"], "application.jpg")
        self.assertEqual(recorder.report["display"]["delivered_fps"], 60)
        self.assertEqual(recorder.report["stability"], {"pid_before": 21, "pid_after": 21, "new_crashes": 0})
        self.assertGreaterEqual(recorder.report["ipa"]["install_to_foreground_seconds"], 0)
        names = [call[0] for call in recorder.calls]
        self.assertLess(names.index("crashes-before"), names.index("ipa-install"))
        self.assertLess(names.index("display-stats"), names.index("foreground-after"))
        self.assertNotIn("Hello", str(recorder.report["manual_checks"]))

    def test_sampling_rejects_missing_or_contradictory_evidence(self):
        for mode in ("pid", "restarted", "not frontmost", "new crash", "truncated", "wrong vm", "no frame", "bad fps", "no executable"):
            with self.subTest(mode=mode):
                args, recorder = self.sampling_fixture()
                replies = recorder.replies
                if mode == "pid": replies["foreground"]["pid"] = 0
                elif mode == "restarted": replies["foreground-after"]["pid"] = 22
                elif mode == "not frontmost": replies["foreground-after"]["verified"] = False
                elif mode == "new crash": replies["crashes-after"]["crashes"][0]["path"] = "/new.ips"
                elif mode == "truncated": replies["crashes-before"]["truncated"] = True
                elif mode == "wrong vm": replies["display-stats"]["vm_id"] = "another-vm"
                elif mode == "no frame": replies["display-stats"]["frames"] = 0
                elif mode == "bad fps": replies["display-stats"]["delivered_fps"] = 120
                elif mode == "no executable": del replies["ipa-inspect"]["executable"]
                with self.assertRaises(acceptance.AcceptanceError):
                    acceptance.verify_guest(args, recorder)
                self.assertNotIn("screenshot", [call[0] for call in recorder.calls])

    def test_verify_stops_on_partial_success_wrong_guest_or_wrong_application(self):
        for mode in ("missing VM", "wrong engine", "starting", "locked", "missing lock state", "installed", "launched", "frontmost", "IPA identity", "foreground identity"):
            with self.subTest(mode=mode):
                replies = self.verify_replies()
                if mode == "missing VM": replies["vm-list"] = []
                elif mode == "wrong engine": replies["vm-list"][0]["engine"] = "vphone-linux"
                elif mode == "starting": replies["vm-list"][0]["state"] = "starting"
                elif mode == "locked": replies["unlock"]["locked"] = True
                elif mode == "missing lock state": replies["unlock"] = {}
                elif mode in ("installed", "launched", "frontmost"): replies["ipa-install"][mode] = False
                elif mode == "IPA identity": replies["ipa-inspect"]["bundle_id"] = "other.app"
                else: replies["foreground"]["bundle_id"] = "other.app"
                recorder = FakeRecorder(self.root, replies)
                with self.assertRaises(acceptance.AcceptanceError):
                    acceptance.verify_guest(self.verify_args(), recorder)
                self.assertNotIn("screenshot", [call[0] for call in recorder.calls])

    def test_recorder_runs_real_process_and_records_failure_and_timeout(self):
        recorder = acceptance.Recorder(Path(sys.executable), self.root / "控制目录", self.root, "test")
        result = recorder.run("utf8", ["-c", "import os,json; print(json.dumps({'root':os.environ['SINAPIS_DATA_DIR']}))"], 5)
        self.assertEqual(result["root"], str(self.root / "控制目录"))
        with self.assertRaises(acceptance.AcceptanceError):
            recorder.run("failure", ["-c", "import sys; print('{}'); sys.exit(4)"], 5)
        with self.assertRaises(acceptance.AcceptanceError):
            recorder.run("timeout", ["-c", "import time; time.sleep(3)"], 0.05)
        with self.assertRaises(acceptance.AcceptanceError):
            recorder.run("bad-json", ["-c", "print('invalid')"], 5)
        self.assertEqual(recorder.report["steps"][1]["exit_code"], 4)
        self.assertTrue(recorder.report["steps"][2]["timed_out"])
        self.assertTrue((self.root / "failure.stderr.log").is_file())

    def test_failed_verification_saves_incomplete_report_and_keeps_existing_evidence(self):
        evidence = self.root / "evidence"
        argv = ["verify", "--cli", sys.executable, "--control-dir", str(self.root / "control"),
                "--evidence", str(evidence), "--vm-directory", str(self.root / "VM"), "--ipa", str(self.root / "Hello.ipa")]
        with patch.object(acceptance.Recorder, "run", return_value=[]):
            self.assertEqual(acceptance.main(argv), 1)
        report = json.loads((evidence / "acceptance.json").read_text(encoding="utf-8"))
        self.assertFalse(report["passed"])
        self.assertIn("expected one registered VM", report["error"])
        with self.assertRaises(FileExistsError):
            acceptance.main(argv)


if __name__ == "__main__":
    unittest.main()
