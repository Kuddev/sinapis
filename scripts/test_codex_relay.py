import importlib.util
import json
import os
from pathlib import Path
import select
import sqlite3
import subprocess
import sys
import tempfile
import time
import unittest


SCRIPT = Path(__file__).with_name("codex_relay.py")
SPEC = importlib.util.spec_from_file_location("codex_relay", SCRIPT)
relay = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(relay)

FAKE_CODEX = r'''#!/usr/bin/env python3
import json, os
from pathlib import Path
import sqlite3, sys, time
root = Path(os.environ["CODEX_HOME"])
calls = root / "calls.jsonl"
number = len(calls.read_text().splitlines()) + 1 if calls.exists() else 1
with calls.open("a") as stream:
    stream.write(json.dumps({"argv": sys.argv[1:], "prompt": sys.stdin.read()}) + "\n")
mode = json.loads((root / "plan.json").read_text())[number - 1]
thread = "fresh-" + str(number)
cwd = sys.argv[sys.argv.index("-C") + 1]
path = root / (thread + ".jsonl")
path.write_text(json.dumps({"type": "session_meta", "payload": {"id": thread}}) + "\n")
with sqlite3.connect(root / "state_5.sqlite") as db:
    db.execute("insert into threads values (?, ?, ?)", (thread, str(path), cwd))
print(json.dumps({"type": "thread.started", "thread_id": thread}), flush=True)
print(json.dumps({"type": "item.completed", "item": {"type": "command_execution", "aggregated_output": "private fixture output"}}), flush=True)
print(json.dumps({"type": "item.completed", "item": {"type": "agent_message", "text": "Fixture progress " + thread}}), flush=True)
if mode == "sleep":
    time.sleep(30)
if mode in ("limit", "auth"):
    code = "session_turn_limit_exceeded" if mode == "limit" else "unauthorized"
    print(json.dumps({"type": "turn.failed", "error": {"message": json.dumps({"error": {"code": code}})}}), flush=True)
    sys.exit(1)
result = {"status": mode if mode in ("complete", "continue", "blocked") else "complete",
          "summary": "synthetic validation", "next_action": "next step", "evidence": ["fixture check passed"]}
if mode == "quote":
    print(json.dumps({"type": "item.completed", "item": {"text": "session_turn_limit_exceeded"}}))
if mode == "no-evidence": result["evidence"] = []
output = Path(sys.argv[sys.argv.index("--output-last-message") + 1])
output.write_text("invalid" if mode == "invalid" else json.dumps(result))
print(json.dumps({"type": "turn.completed"}), flush=True)
'''


class RelayTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.repo = self.root / "repo"
        self.repo.mkdir()
        self.home = self.root / "codex"
        self.home.mkdir()
        self.state = self.root / "state"
        self.env = dict(os.environ, CODEX_HOME=str(self.home))
        subprocess.run(["git", "init", "-q", "-b", "test"], cwd=self.repo, check=True)
        subprocess.run(["git", "-c", "user.name=Test", "-c", "user.email=test@example.invalid",
                        "commit", "-q", "--allow-empty", "-m", "fixture"], cwd=self.repo, check=True)
        self.source = self.home / "source.jsonl"
        self.source.write_text("", encoding="utf-8")
        self.record("session_meta", {"id": "source", "model_provider": "test-provider"})
        self.record("turn_context", {"model": "test-model", "effort": "high", "approval_policy": "never",
                                     "sandbox_policy": {"type": "read-only"}})
        self.record("event_msg", {"type": "task_started", "turn_id": "turn-1"})
        with sqlite3.connect(self.home / "state_5.sqlite") as db:
            db.execute("create table threads (id text primary key, rollout_path text, cwd text)")
            db.execute("insert into threads values (?, ?, ?)", ("source", str(self.source), str(self.repo)))
        self.task = self.root / "task.md"
        self.task.write_text("Complete the fixture task.\n", encoding="utf-8")
        self.fake = self.root / "codex-fake"
        self.fake.write_text(FAKE_CODEX, encoding="utf-8")
        self.fake.chmod(0o700)

    def record(self, kind, payload):
        with self.source.open("a", encoding="utf-8") as stream:
            stream.write(json.dumps({"type": kind, "payload": payload}) + "\n")

    def cli(self, *args, expected=0):
        result = subprocess.run([sys.executable, str(SCRIPT), "--state-dir", str(self.state), *args],
                                env=self.env, capture_output=True, text=True, timeout=15)
        self.assertEqual(result.returncode, expected, result.stdout + result.stderr)
        return result

    def initialize(self, after=False):
        self.cli("init", "--thread", "source", "--cwd", str(self.repo),
                 "--task-file", str(self.task), "--codex", str(self.fake),
                 *(["--after-turn"] if after else []))

    def terminal(self, error=None):
        self.record("event_msg", {"type": "task_complete", "turn_id": "turn-1", "error": error})

    def plan(self, *modes):
        (self.home / "plan.json").write_text(json.dumps(modes))

    def state_json(self):
        return json.loads((self.state / "state.json").read_text())

    def test_limit_starts_fresh_sessions_and_preserves_work(self):
        dirty = self.repo / "existing.txt"
        dirty.write_text("existing work")
        self.terminal({"message": json.dumps({"error": {"code": relay.LIMIT}})})
        self.plan("limit", "continue", "complete")
        self.initialize()
        self.cli("run", "--interval", "0.05")
        state = self.state_json()
        self.assertEqual(state["status"], "complete")
        self.assertEqual([s["thread_id"] for s in state["sessions"]], ["fresh-1", "fresh-2", "fresh-3"])
        self.assertEqual(dirty.read_text(), "existing work")
        calls = [json.loads(line) for line in (self.home / "calls.jsonl").read_text().splitlines()]
        for call in calls:
            self.assertNotIn("resume", call["argv"])
            self.assertNotIn("fork", call["argv"])
            self.assertIn("test-model", call["argv"])
            self.assertIn('model_provider="test-provider"', call["argv"])
            self.assertIn("read-only", call["argv"])
            self.assertIn("Complete the fixture task", call["prompt"])
        self.assertEqual((self.state / "state.json").stat().st_mode & 0o777, 0o600)

    def test_waits_for_the_actual_latest_turn(self):
        self.terminal({"message": relay.LIMIT})
        self.record("event_msg", {"type": "task_started", "turn_id": "turn-2"})
        source = relay.Rollout(self.source).poll()
        self.assertIsNone(relay.initial_reason(source, True))
        self.record("event_msg", {"type": "task_complete", "turn_id": "turn-1", "error": {"message": relay.LIMIT}})
        self.assertIsNone(relay.initial_reason(source.poll(), True))
        self.record("event_msg", {"type": "task_complete", "turn_id": "turn-2"})
        self.assertEqual(relay.initial_reason(source.poll(), True), "source_turn_completed")

    def test_partial_record_is_not_lost(self):
        source = relay.Rollout(self.source).poll()
        part = json.dumps({"type": "event_msg", "payload": {"type": "task_complete", "turn_id": "turn-1"}})
        with self.source.open("a") as stream:
            stream.write(part[:15])
        self.assertEqual(source.poll().phase, "active")
        with self.source.open("a") as stream:
            stream.write(part[15:] + "\n")
        self.assertEqual(source.poll().phase, "completed")

    def test_normal_completion_requires_after_turn(self):
        self.terminal()
        source = relay.Rollout(self.source).poll()
        self.assertIsNone(relay.initial_reason(source, False))
        self.assertEqual(relay.initial_reason(source, True), "source_turn_completed")

    def test_non_limit_error_does_not_restart(self):
        self.terminal({"message": "quota_exhausted"})
        self.initialize()
        self.cli("run", "--interval", "0.05", expected=1)
        self.assertFalse((self.home / "calls.jsonl").exists())
        self.assertEqual(self.state_json()["status"], "failed")

    def test_cli_auth_failure_stops(self):
        self.terminal()
        self.plan("auth")
        self.initialize(after=True)
        self.cli("run", "--interval", "0.05", expected=1)
        self.assertEqual(len(self.state_json()["sessions"]), 1)

    def test_quoted_error_does_not_restart(self):
        self.terminal()
        self.plan("quote")
        self.initialize(after=True)
        self.cli("run", "--interval", "0.05")
        self.assertEqual(self.state_json()["status"], "complete")
        self.assertEqual(len(self.state_json()["sessions"]), 1)

    def test_repeated_immediate_limits_stop(self):
        self.terminal()
        self.plan("limit", "limit", "limit")
        self.initialize(after=True)
        self.cli("run", "--interval", "0.05", expected=1)
        self.assertEqual(len(self.state_json()["sessions"]), 3)
        self.assertIn("Three fresh sessions", self.state_json()["error"])

    def test_blocked_task_stops(self):
        self.terminal()
        self.plan("blocked")
        self.initialize(after=True)
        self.cli("run", "--interval", "0.05")
        self.assertEqual(self.state_json()["status"], "blocked")

    def test_invalid_result_and_missing_evidence_fail(self):
        self.terminal()
        for mode in ("invalid", "no-evidence"):
            with self.subTest(mode=mode):
                self.state = self.root / mode
                (self.home / "calls.jsonl").unlink(missing_ok=True)
                with sqlite3.connect(self.home / "state_5.sqlite") as db:
                    db.execute("delete from threads where id != 'source'")
                self.plan(mode)
                self.initialize(after=True)
                self.cli("run", "--interval", "0.05", expected=1)
                self.assertEqual(self.state_json()["status"], "failed")

    def test_state_cannot_be_in_repository(self):
        self.state = self.repo / "private-state"
        result = self.cli("init", "--thread", "source", "--cwd", str(self.repo),
                          "--task-file", str(self.task), expected=1)
        self.assertIn("outside the repository", result.stderr)

    def test_single_controller_and_stop_before_handoff(self):
        self.initialize(after=True)
        controller = subprocess.Popen([sys.executable, str(SCRIPT), "--state-dir", str(self.state),
                                       "run", "--interval", "0.05"], env=self.env,
                                      stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        self.addCleanup(lambda: controller.poll() is None and controller.kill())
        deadline = time.monotonic() + 5
        while time.monotonic() < deadline and self.state_json()["status"] != "waiting":
            time.sleep(.02)
        self.cli("run", "--interval", "0.05", expected=1)
        self.cli("stop")
        self.assertEqual(controller.wait(timeout=5), 0)
        self.assertEqual(self.state_json()["status"], "stopped")
        self.assertFalse((self.home / "calls.jsonl").exists())

    def test_stop_terminates_owned_child(self):
        self.terminal()
        self.plan("sleep")
        self.initialize(after=True)
        controller = subprocess.Popen([sys.executable, str(SCRIPT), "--state-dir", str(self.state),
                                       "run", "--interval", "0.05"], env=self.env,
                                      stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        self.addCleanup(lambda: controller.poll() is None and controller.kill())
        deadline = time.monotonic() + 5
        while time.monotonic() < deadline:
            state = self.state_json()
            if state.get("thread_id"):
                break
            time.sleep(.02)
        self.assertEqual(state.get("thread_id"), "fresh-1")
        child = state["sessions"][-1]
        self.cli("stop")
        self.assertEqual(controller.wait(timeout=5), 130)
        self.assertIsNone(relay.process_stamp(child["pid"]))
        self.assertEqual(self.state_json()["status"], "stopped")

    def test_follow_observes_session_handoffs_without_exposing_tool_output(self):
        self.plan("limit", "continue", "complete")
        self.initialize(after=True)
        viewer = subprocess.Popen([sys.executable, str(SCRIPT), "--state-dir", str(self.state),
                                   "follow", "--interval", "0.05"], env=self.env,
                                  stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
        self.addCleanup(lambda: viewer.poll() is None and viewer.kill())
        # Wait for the ready snapshot before releasing the source turn.
        self.assertTrue(select.select([viewer.stdout], [], [], 5)[0])
        self.assertIn('"status": "ready"', viewer.stdout.readline())
        self.terminal()
        self.cli("run", "--interval", "0.1")
        stdout, stderr = viewer.communicate(timeout=5)
        self.assertEqual(viewer.returncode, 0, stderr)
        for thread in ("fresh-1", "fresh-2", "fresh-3"):
            self.assertIn("Fixture progress " + thread, stdout)
        self.assertIn('"status": "complete"', stdout)
        self.assertNotIn("private fixture output", stdout)
        self.assertFalse((self.state / "STOP").exists())
        status = json.loads(self.cli("status").stdout)
        self.assertFalse(status["controller_alive"])
        self.assertFalse(status["worker_alive"])
        self.assertEqual(status["last_agent_message"], "Fixture progress fresh-3")
        self.assertEqual(status["resume_command"], "codex resume fresh-3")
        self.assertIsNotNone(status["last_activity_at"])

    def test_closing_follow_keeps_the_controller_and_worker_running(self):
        self.terminal()
        self.plan("sleep")
        self.initialize(after=True)
        controller = subprocess.Popen([sys.executable, str(SCRIPT), "--state-dir", str(self.state),
                                       "run", "--interval", "0.05"], env=self.env,
                                      stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        self.addCleanup(lambda: controller.poll() is None and controller.kill())
        viewer = subprocess.Popen([sys.executable, str(SCRIPT), "--state-dir", str(self.state),
                                   "follow", "--interval", "0.05"], env=self.env,
                                  stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        self.addCleanup(lambda: viewer.poll() is None and viewer.kill())
        deadline = time.monotonic() + 5
        while time.monotonic() < deadline and not self.state_json().get("thread_id"):
            time.sleep(.02)
        self.assertEqual(self.state_json().get("thread_id"), "fresh-1")
        viewer.terminate()
        self.assertEqual(viewer.wait(timeout=5), 130)
        status = json.loads(self.cli("status").stdout)
        self.assertTrue(status["controller_alive"])
        self.assertTrue(status["worker_alive"])
        self.assertFalse(status["stop_requested"])
        self.cli("stop")
        self.assertEqual(controller.wait(timeout=5), 130)

    def test_progress_retries_partial_records_and_ignores_tool_output(self):
        path = self.root / "events.jsonl"
        progress = relay.Progress(path)
        self.assertEqual(progress.poll(), [])
        event = json.dumps({"type": "item.completed", "item": {
            "type": "agent_message", "text": "恢复继续"}}, ensure_ascii=False).encode("utf-8")
        split = event.index("恢".encode("utf-8")) + 1
        path.write_bytes(event[:split])
        self.assertEqual(progress.poll(), [])
        with path.open("ab") as stream:
            stream.write(event[split:] + b"\n")
            stream.write(json.dumps({"type": "item.completed", "item": {
                "type": "command_execution", "aggregated_output": "private fixture output"}}).encode() + b"\n")
        self.assertEqual(progress.poll(), ["恢复继续"])
        self.assertEqual(progress.poll(), [])


if __name__ == "__main__":
    unittest.main()
