#!/usr/bin/env python3
"""Time a clean native provision, resume a restore, or verify a running guest and IPA."""
import argparse
from datetime import datetime, timezone
import hashlib
import json
import math
import os
from pathlib import Path
import re
import subprocess
import sys
import time


class AcceptanceError(RuntimeError):
    pass


def write_json(path, value):
    with path.open("x", encoding="utf-8") as output:
        os.chmod(path, 0o600)
        json.dump(value, output, ensure_ascii=False, indent=2)
        output.write("\n")


class Recorder:
    def __init__(self, cli, control, evidence, mode):
        self.cli = str(cli)
        self.evidence = evidence
        self.env = dict(os.environ, SINAPIS_DATA_DIR=str(control))
        self.report = {"schema": 1, "mode": mode, "started": datetime.now(timezone.utc).isoformat(),
                       "host": sys.platform, "cli_sha256": digest(cli),
                       "passed": False, "steps": []}

    def run(self, name, args, timeout):
        output, errors = self.evidence / (name + ".json"), self.evidence / (name + ".stderr.log")
        step = {"name": name, "stdout": output.name, "stderr": errors.name}
        started = time.monotonic()
        self.report["steps"].append(step)
        try:
            with output.open("xb") as out, errors.open("xb") as err:
                os.chmod(output, 0o600)
                os.chmod(errors, 0o600)
                result = subprocess.run([self.cli, *args], stdout=out, stderr=err,
                                        env=self.env, timeout=timeout, check=False)
            step["exit_code"] = result.returncode
            if result.returncode:
                raise AcceptanceError(f"{name} exited {result.returncode}; see {errors}")
            if output.stat().st_size > 16 << 20:
                raise AcceptanceError(f"{name} output exceeds 16 MiB")
            try:
                return json.loads(output.read_text(encoding="utf-8"))
            except (ValueError, UnicodeError) as exc:
                raise AcceptanceError(f"{name} did not return UTF-8 JSON") from exc
        except subprocess.TimeoutExpired as exc:
            step["timed_out"] = True
            raise AcceptanceError(f"{name} exceeded {timeout} seconds") from exc
        finally:
            step["seconds"] = round(time.monotonic() - started, 6)


def digest(path):
    with path.open("rb") as source:
        return hashlib.file_digest(source, "sha256").hexdigest()


def resume_install(args, recorder):
    if not args.resume_only:
        # Only paths enter this document. The daemon reads the existing secret file.
        inputs = {name: str(getattr(args, name)) for name in
                  ("restore_directory", "host_key_file", "password_file", "payload_manifest")}
        document = recorder.evidence / "install-inputs.json"
        write_json(document, inputs)
        bound = recorder.run("attach-install", ["--json", "task", "attach-install", "--data-dir", str(args.control_dir),
                              "--inputs", str(document), args.task], args.timeout)
        bound_task = bound.get("task") if isinstance(bound, dict) else None
        if not isinstance(bound_task, dict) or bound_task.get("id") != args.task or bound_task.get("state") != "waiting":
            raise AcceptanceError("binding did not return the selected task")
    result = recorder.run("resume", ["--json", "task", "resume", "--data-dir", str(args.control_dir),
                          "--wait", f"{args.timeout}s", args.task], args.timeout + 15)
    completed_task(result, recorder, args.task)
    recorder.report["next"] = "Run verify, then check the native device view and touch input."


def completed_task(result, recorder, expected_id=None):
    task = result.get("task") if isinstance(result, dict) else None
    if (not isinstance(task, dict) or not isinstance(task.get("id"), str) or
            not re.fullmatch(r"[0-9a-f]{32}", task["id"]) or (expected_id and task["id"] != expected_id)):
        raise AcceptanceError("preparation did not return the selected task")
    recorder.report["task"] = {"id": task["id"], "state": task.get("state")}
    required = {"engine", "firmware", "components", "verify", "firmware.build", "restore", "install", "boot", "setup"}
    entries = task.get("steps")
    if not isinstance(entries, list) or any(not isinstance(step, dict) or not isinstance(step.get("id"), str) for step in entries):
        raise AcceptanceError("preparation returned malformed task steps")
    steps = {step.get("id"): step.get("state") for step in entries}
    if len(steps) != len(entries) or task.get("state") != "completed" or any(steps.get(name) != "completed" for name in required):
        raise AcceptanceError(f"task remains {task.get('state')}; installation/boot/setup acceptance is incomplete")
    recorder.report["task"]["steps"] = [{k: step[k] for k in ("id", "state", "seconds", "bytes") if k in step}
                                         for step in entries]


def cold_start(args, recorder):
    args.control_dir.mkdir(parents=True, exist_ok=False, mode=0o700)
    command = ["--json", "vm", "provision", "--data-dir", str(args.control_dir),
               "--directory", str(args.vm_directory), "--version", args.version, "--wait", f"{args.timeout}s"]
    if args.inputs:
        command += ["--inputs", str(args.inputs)]
    start = time.monotonic()
    result = recorder.run("provision", command, args.timeout + 15)
    completed_task(result, recorder)
    recorder.report["provision_seconds"] = round(time.monotonic() - start, 6)
    endpoint = unlocked_guest(args, recorder)
    recorder.report["to_unlock_seconds"] = round(time.monotonic() - start, 6)
    record_screenshot(recorder, endpoint, "home.jpg")
    foreground_pid(recorder, endpoint, "com.apple.springboard", "home-foreground")
    recorder.report["to_confirmed_home_seconds"] = round(time.monotonic() - start, 6)
    recorder.report["manual_checks"] = ["Review home.jpg for a usable home screen"]


def foreground_pid(recorder, endpoint, bundle_id, name):
    result = recorder.run(name, ["ios", "foreground", "--endpoint", endpoint], 100)
    if not isinstance(result, dict) or result.get("bundle_id") != bundle_id or result.get("verified") is not True:
        raise AcceptanceError("independent foreground query did not confirm the selected application")
    return result.get("pid")


def crash_paths(recorder, endpoint, bundle_id, name):
    result = recorder.run(name, ["ios", "crashes", "--endpoint", endpoint, "--bundle-id", bundle_id, "--limit", "1000"], 100)
    entries = result.get("crashes") if isinstance(result, dict) else None
    if (not isinstance(entries, list) or result.get("truncated") is not False or
            type(result.get("count")) is not int or result["count"] != len(entries)):
        raise AcceptanceError("incomplete crash report inventory")
    paths = set()
    for entry in entries:
        path = entry.get("path") if isinstance(entry, dict) else None
        if not isinstance(path, str) or not path.startswith("/") or path in paths:
            raise AcceptanceError("invalid crash report identity")
        paths.add(path)
    return paths


def sample_display(args, recorder, endpoint, pid, baseline):
    if type(pid) is not int or pid <= 0:
        raise AcceptanceError("sampling requires a verified foreground PID")
    vm_id = recorder.report["vm_id"]
    seconds = args.sample_seconds
    stats = recorder.run("display-stats", ["vm", "display-stats", "--data-dir", str(args.control_dir),
                         "--seconds", str(seconds), vm_id], seconds + 50)
    if (not isinstance(stats, dict) or stats.get("vm_id") != vm_id or stats.get("sample_seconds") != seconds or
            type(stats.get("frames")) is not int or stats["frames"] < 1 or
            type(stats.get("delivered_fps")) not in (float, int) or
            not math.isclose(stats["delivered_fps"], (stats["frames"] - 1) / seconds)):
        raise AcceptanceError("invalid native frame delivery sample")
    recorder.report["display"] = stats
    current = crash_paths(recorder, endpoint, args.bundle_id, "crashes-after")
    stability = {"pid_before": pid, "new_crashes": len(current - baseline)}
    recorder.report["stability"] = stability
    if stability["new_crashes"]:
        raise AcceptanceError("new application crash report during acceptance")
    end = foreground_pid(recorder, endpoint, args.bundle_id, "foreground-after")
    stability["pid_after"] = end
    if type(end) is not int or end != pid:
        raise AcceptanceError("foreground PID changed during sampling")


def unlocked_guest(args, recorder):
    devices = recorder.run("vm-list", ["vm", "list", "--data-dir", str(args.control_dir)], 30)
    if not isinstance(devices, list):
        raise AcceptanceError("vm list did not return a device list")
    selected = [vm for vm in devices if isinstance(vm, dict) and isinstance(vm.get("directory"), str) and
                os.path.normcase(os.path.realpath(vm.get("directory", ""))) == os.path.normcase(str(args.vm_directory))]
    if len(selected) != 1:
        raise AcceptanceError("expected one registered VM for the selected directory")
    vm = selected[0]
    endpoint = vm.get("endpoint")
    if vm.get("engine") != "sinapis-ios" or vm.get("state") != "running" or not isinstance(vm.get("id"), str) or not isinstance(endpoint, str) or not endpoint:
        raise AcceptanceError("daemon has not confirmed that the selected native guest is running")
    recorder.report["vm_id"] = vm["id"]
    recorder.run("health", ["ios", "health", "--endpoint", endpoint], 30)
    unlocked = recorder.run("unlock", ["ios", "unlock", "--endpoint", endpoint,
                            "--timeout", f"{min(args.timeout, 300)}s"], min(args.timeout, 300) + 15)
    if not isinstance(unlocked, dict) or unlocked.get("locked") is not False:
        raise AcceptanceError("guest did not confirm that the Lock Screen was dismissed")
    recorder.report["unlocked"] = True
    return endpoint


def record_screenshot(recorder, endpoint, filename):
    shot = recorder.evidence / filename
    recorder.run("screenshot", ["ios", "screenshot", "--endpoint", endpoint, "--output", str(shot), "--max-dimension", "960"], 100)
    if not shot.is_file() or not 0 < shot.stat().st_size < 1_048_576:
        raise AcceptanceError("guest screenshot is missing or exceeds the 1 MiB review limit")
    recorder.report["screenshot"] = {"path": shot.name, "bytes": shot.stat().st_size, "sha256": digest(shot)}
    return shot


def verify_guest(args, recorder):
    endpoint = unlocked_guest(args, recorder)
    inspected = recorder.run("ipa-inspect", ["ipa", "inspect", str(args.ipa)], 30)
    if not isinstance(inspected, dict) or inspected.get("bundle_id") != args.bundle_id:
        raise AcceptanceError("IPA bundle ID differs from the selected acceptance application")
    hello = args.bundle_id == "dev.sinapis.hello"
    executable = inspected.get("executable", "SinapisHello" if hello else None)
    if not isinstance(executable, str) or not executable.strip() or any(c in executable for c in "/\\\x00\r\n"):
        raise AcceptanceError("IPA inspection did not return a valid executable name")
    if args.sample_seconds:
        baseline = crash_paths(recorder, endpoint, args.bundle_id, "crashes-before")
    started = time.monotonic()
    installed = recorder.run("ipa-install", ["--json", "ios", "install", "--endpoint", endpoint,
                              "--launch", "--timeout", f"{args.timeout}s", str(args.ipa)], args.timeout + 15)
    if not isinstance(installed, dict):
        raise AcceptanceError("IPA installation did not return a result")
    recorder.report["ipa"] = {key: installed.get(key) for key in ("bundle_id", "installed", "launched", "frontmost")}
    recorder.report["ipa"].update(executable=executable, version=inspected.get("version"), build=inspected.get("build"))
    if installed.get("bundle_id") != args.bundle_id or any(installed.get(key) is not True for key in ("installed", "launched", "frontmost")):
        raise AcceptanceError("IPA installation, process launch and foreground confirmation did not all succeed")
    pid = foreground_pid(recorder, endpoint, args.bundle_id, "foreground")
    recorder.report["ipa"]["install_to_foreground_seconds"] = round(time.monotonic() - started, 6)
    if args.sample_seconds:
        sample_display(args, recorder, endpoint, pid, baseline)
    shot = record_screenshot(recorder, endpoint, "hello.jpg" if hello else "application.jpg")
    recorder.run("logs", ["ios", "logs", "--endpoint", endpoint, "--process=" + executable, "--seconds", "5"], 100)
    checks = [f"Review {shot.name} and the native device view"]
    if hello:
        checks.append("Click Hello three times and verify Taps: 3")
    recorder.report["manual_checks"] = checks + ["Measure real scrolling and input latency"]


def parser():
    result = argparse.ArgumentParser(description=__doc__)
    sub = result.add_subparsers(dest="mode", required=True)
    for mode in ("cold", "resume", "verify"):
        command = sub.add_parser(mode)
        for name in ("cli", "control-dir", "evidence"):
            command.add_argument("--" + name, type=Path, required=True)
        command.add_argument("--timeout", type=int, default=600 if mode == "verify" else 14400)
        if mode == "cold":
            command.add_argument("--vm-directory", type=Path, required=True)
            command.add_argument("--version", required=True)
            command.add_argument("--inputs", type=Path, help="Optional native inputs with both images sourced remotely")
        elif mode == "resume":
            command.add_argument("--task", required=True)
            command.add_argument("--resume-only", action="store_true",
                                 help="Continue the saved installation/boot without rebinding inputs")
            for name in ("restore-directory", "host-key-file", "password-file", "payload-manifest"):
                command.add_argument("--" + name, type=Path)
        else:
            command.add_argument("--vm-directory", type=Path, required=True)
            command.add_argument("--ipa", type=Path, required=True)
            command.add_argument("--bundle-id", default="dev.sinapis.hello")
            command.add_argument("--sample-seconds", type=int, default=0,
                                 help="Sample headless frame delivery, PID and crash reports for 1-300 seconds")
    return result


def main(argv=None):
    args = parser().parse_args(argv)
    for name, value in vars(args).items():
        if isinstance(value, Path):
            setattr(args, name, value.resolve())
    if not args.cli.is_file() or not 0 < args.timeout <= 21600:
        raise AcceptanceError("CLI file or timeout is invalid")
    if args.mode == "verify" and not 0 <= args.sample_seconds <= 300:
        raise AcceptanceError("sample duration must be 0-300 seconds")
    if args.mode == "resume" and not re.fullmatch(r"[0-9a-f]{32}", args.task):
        raise AcceptanceError("task ID must contain 32 lowercase hexadecimal characters")
    if args.mode == "resume":
        names = ("restore_directory", "host_key_file", "password_file", "payload_manifest")
        supplied = [name for name in names if getattr(args, name) is not None]
        if args.resume_only and supplied:
            raise AcceptanceError("--resume-only uses the saved inputs; omit installation input paths")
        if not args.resume_only and len(supplied) != len(names):
            raise AcceptanceError("provide all four installation input paths, or use --resume-only after binding")
    root = Path(__file__).resolve().parents[1]
    if (root / ".git").exists() and args.evidence.is_relative_to(root):
        raise AcceptanceError("keep acceptance evidence outside the source repository")
    if args.mode == "cold":
        for path in (args.control_dir, args.vm_directory):
            if path.exists() or path.is_relative_to(root) or args.evidence.is_relative_to(path) or path.is_relative_to(args.evidence):
                raise AcceptanceError("cold start needs new control and VM paths outside the source and evidence trees")
        if args.control_dir.is_relative_to(args.vm_directory):
            raise AcceptanceError("keep the control directory outside the VM")
        if args.inputs:
            if args.inputs.stat().st_size > 1 << 20:
                raise AcceptanceError("oversized native inputs")
            try:
                inputs = json.loads(args.inputs.read_text(encoding="utf-8"))
            except ValueError as exc:
                raise AcceptanceError("invalid native inputs") from exc
            if not isinstance(inputs, dict) or inputs.get("prepared_restore"):
                raise AcceptanceError("cold start cannot adopt a prepared restore tree")
            for name in ("iphone", "cloudos"):
                image = inputs.get(name)
                if (not isinstance(image, dict) or image.get("path") or image.get("directory") or
                        not (image.get("url") or image.get("object"))):
                    raise AcceptanceError("cold start requires remote iPhone and CloudOS images")
    args.evidence.mkdir(parents=True, exist_ok=False, mode=0o700)
    recorder = Recorder(args.cli, args.control_dir, args.evidence, args.mode)
    try:
        {"cold": cold_start, "resume": resume_install, "verify": verify_guest}[args.mode](args, recorder)
        recorder.report["passed"] = True
    except (AcceptanceError, OSError, KeyboardInterrupt) as exc:
        recorder.report["error"] = str(exc) or "interrupted"
    finally:
        recorder.report["finished"] = datetime.now(timezone.utc).isoformat()
        write_json(args.evidence / "acceptance.json", recorder.report)
    print(json.dumps({"passed": recorder.report["passed"], "report": str(args.evidence / "acceptance.json")}, ensure_ascii=False))
    return 0 if recorder.report["passed"] else 1


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (AcceptanceError, OSError) as exc:
        print(str(exc), file=sys.stderr)
        sys.exit(1)
