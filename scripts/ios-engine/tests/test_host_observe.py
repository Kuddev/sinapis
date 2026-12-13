#!/usr/bin/env python3
"""Synthetic procfs counters for the Linux host sampler."""
import importlib.util
import json
from pathlib import Path
import tempfile
import unittest
from unittest import mock


spec = importlib.util.spec_from_file_location("host_observe", Path(__file__).with_name("host-observe.py"))
host = importlib.util.module_from_spec(spec)
spec.loader.exec_module(host)


def write_stat(path, name="qemu", ticks=0, start=100, state="S"):
    row = [state] + [0] * 19
    row[11], row[12], row[19] = ticks, 1, start
    (path / "stat").write_text(f"{path.name} ({name}) " + " ".join(map(str, row)), encoding="utf-8")


class HostTests(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.root = Path(folder.name)
        self.out = self.root / "host.jsonl"
        self.proc = self.root / "123"
        self.tasks = self.proc / "task"
        for tid, name in (("123", "unknown ) task"), ("124", "CPU 0/TCG"), ("125", "llvmpipe-0")):
            task = self.tasks / tid
            task.mkdir(parents=True)
            write_stat(task, name)
        write_stat(self.proc)
        (self.proc / "status").write_text("VmRSS:\t4096 kB\nVmSwap:\t10 kB\n", encoding="ascii")
        (self.root / "meminfo").write_text("MemAvailable: 123456 kB\n", encoding="ascii")
        (self.root / "stat").write_text("cpu 100 0 0 0 0 0 0 0 20 0\n", encoding="ascii")
        (self.tasks / "124/schedstat").write_text("100 200 1\n", encoding="ascii")

    def read(self):
        return host.snapshot(self.root, 123, 100)

    def test_cpu_wait_steal_and_memory(self):
        old = self.read()
        (self.root / "stat").write_text("cpu 190 0 0 0 0 0 0 10 80 0\n", encoding="ascii")
        (self.tasks / "124/schedstat").write_text("700000100 30000200 9\n", encoding="ascii")
        write_stat(self.tasks / "125", "llvmpipe-0", ticks=11)
        write_stat(self.tasks / "123", "unknown ) task", ticks=5)
        row = host.interval(old, self.read(), 100)
        self.assertEqual(row["vcpu"]["cpu_ms"], 700)
        self.assertEqual(row["vcpu"]["wait_ms"], 30)
        self.assertEqual(row["renderer"]["cpu_ms"], 110)
        self.assertIsNone(row["renderer"]["wait_ms"])
        self.assertEqual(row["other"]["cpu_ms"], 50)
        self.assertEqual(row["steal_pct"], 10)
        self.assertEqual(row["rss_kib"], 4096)
        self.assertEqual(row["swap_kib"], 10)
        self.assertEqual(row["mem_available_kib"], 123456)
        self.assertNotIn("unknown", json.dumps(row))

    def test_recycled_tid_and_zero_schedstat(self):
        old = self.read()
        write_stat(self.tasks / "123", start=105, ticks=91)
        write_stat(self.tasks / "124", "CPU 0/TCG", ticks=5)
        (self.tasks / "124/schedstat").write_text("0 0 0\n", encoding="ascii")
        (self.tasks / "125/stat").unlink()
        row = host.interval(old, self.read(), 100, {(123, 100)})
        self.assertEqual(row["vcpu"]["count"], 1)
        self.assertEqual(row["vcpu"]["cpu_ms"], 50)
        self.assertIsNone(row["vcpu"]["wait_ms"])
        self.assertEqual(row["renderer"]["count"], 0)
        self.assertEqual(row["other"]["measured"], 0)
        self.assertIsNone(row["steal_pct"])

    def test_explicit_threads_and_exclusive_create(self):
        with self.assertRaises(ValueError):
            host.collect(123, self.out, 1, [999], self.root)
        with mock.patch.object(host.time, "sleep"):
            host.collect(123, self.out, 1, [123], self.root)
        self.assertEqual(json.loads(self.out.read_text())["vcpu"]["count"], 2)
        self.assertEqual(self.out.stat().st_mode & 0o777, 0o600)
        with self.assertRaises(FileExistsError):
            host.collect(123, self.out, 1, root=self.root)

    def test_process_disappears_zombie_or_pid_reused(self):
        for i, change in enumerate((lambda: (self.proc / "stat").unlink(),
                                    lambda: write_stat(self.proc, state="Z"),
                                    lambda: write_stat(self.proc, start=101))):
            write_stat(self.proc)
            path = self.root / f"out-{i}"
            with mock.patch.object(host.time, "sleep", side_effect=lambda _: change()):
                result = host.collect(123, path, 3, root=self.root)
            self.assertIn("exited", result)
            self.assertEqual(path.read_bytes(), b"")

    def test_summary_uses_elapsed_time_and_half_open_bounds(self):
        row = host.interval(self.read(), self.read(), 100)
        row["vcpu"]["cpu_ms"] = 500
        with self.out.open("w", encoding="utf-8") as out:
            for i in (1, 2, 3):
                row["vcpu"]["wait_ms"] = 3 * i
                print(json.dumps(dict(row, unix_ms=i * 1000, interval_ms=i * 1000)), file=out)
            out.write('{"unix_ms":')  # Ignore a partial record during collection.
        summary = host.summarize(self.out, 1000, 3000)
        self.assertEqual(summary["intervals"], 2)
        self.assertEqual(summary["vcpu"]["cpu_pct"], 33.33)
        self.assertEqual(summary["vcpu"]["wait_ms"], 9)
        self.assertEqual(summary["vcpu"]["peak_wait_end_unix_ms"], 2000)
        self.assertIsNone(summary["renderer"]["wait_ms"])
        with self.assertRaises(ValueError):
            host.summarize(self.out, 4000)


if __name__ == "__main__":
    unittest.main()
