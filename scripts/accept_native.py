#!/usr/bin/env python3
"""Resume a restored native task or record guest/IPA acceptance through the CLI."""
import argparse
from datetime import datetime, timezone
import hashlib
import json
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
    result = recorder.run("resume", ["--json", "task", "resume", "--data-dir", str(args.control_dir), args.task], args.timeout)
    task = result.get("task") if isinstance(result, dict) else None
    if not isinstance(task, dict) or task.get("id") != args.task:
        raise AcceptanceError("resume did not return the selected task")
    recorder.report["task"] = {"id": args.task, "state": task.get("state")}
    required = {"engine", "firmware", "components", "verify", "firmware.build", "restore", "install", "boot", "setup"}
    entries = task.get("steps")
    if not isinstance(entries, list) or any(not isinstance(step, dict) for step in entries):
        raise AcceptanceError("resume returned malformed task steps")
    steps = {step.get("id"): step.get("state") for step in entries}
    if task.get("state") != "completed" or any(steps.get(name) != "completed" for name in required):
        raise AcceptanceError(f"task remains {task.get('state')}; installation/boot/setup acceptance is incomplete")
    recorder.report["next"] = "Run verify, then check the native device view and touch input."


def verify_guest(args, recorder):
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
    inspected = recorder.run("ipa-inspect", ["ipa", "inspect", str(args.ipa)], 30)
    if not isinstance(inspected, dict) or inspected.get("bundle_id") != args.bundle_id:
        raise AcceptanceError("IPA bundle ID differs from the selected acceptance application")
    installed = recorder.run("ipa-install", ["--json", "ios", "install", "--endpoint", endpoint,
                              "--launch", "--timeout", f"{args.timeout}s", str(args.ipa)], args.timeout + 15)
    if not isinstance(installed, dict):
        raise AcceptanceError("IPA installation did not return a result")
    recorder.report["ipa"] = {key: installed.get(key) for key in ("bundle_id", "installed", "launched", "frontmost")}
    if installed.get("bundle_id") != args.bundle_id or any(installed.get(key) is not True for key in ("installed", "launched", "frontmost")):
        raise AcceptanceError("IPA installation, process launch and foreground confirmation did not all succeed")
    foreground = recorder.run("foreground", ["ios", "foreground", "--endpoint", endpoint], 100)
    if not isinstance(foreground, dict) or foreground.get("bundle_id") != args.bundle_id or foreground.get("verified") is not True:
        raise AcceptanceError("independent foreground query did not confirm the sample application")
    shot = recorder.evidence / "hello.jpg"
    recorder.run("screenshot", ["ios", "screenshot", "--endpoint", endpoint, "--output", str(shot), "--max-dimension", "960"], 100)
    if not shot.is_file() or not 0 < shot.stat().st_size < 1_048_576:
        raise AcceptanceError("guest screenshot is missing or exceeds the 1 MiB review limit")
    recorder.report["screenshot"] = {"path": shot.name, "bytes": shot.stat().st_size, "sha256": digest(shot)}
    recorder.run("logs", ["ios", "logs", "--endpoint", endpoint, "--process", "SinapisHello", "--seconds", "5"], 100)
    recorder.report["manual_checks"] = ["Review hello.jpg and the native device view", "Click Hello three times and verify Taps: 3", "Measure real scrolling and input latency"]


def parser():
    result = argparse.ArgumentParser(description=__doc__)
    sub = result.add_subparsers(dest="mode", required=True)
    for mode in ("resume", "verify"):
        command = sub.add_parser(mode)
        for name in ("cli", "control-dir", "evidence"):
            command.add_argument("--" + name, type=Path, required=True)
        command.add_argument("--timeout", type=int, default=14400 if mode == "resume" else 600)
        if mode == "resume":
            command.add_argument("--task", required=True)
            command.add_argument("--resume-only", action="store_true",
                                 help="Continue the saved installation/boot without rebinding inputs")
            for name in ("restore-directory", "host-key-file", "password-file", "payload-manifest"):
                command.add_argument("--" + name, type=Path)
        else:
            command.add_argument("--vm-directory", type=Path, required=True)
            command.add_argument("--ipa", type=Path, required=True)
            command.add_argument("--bundle-id", default="dev.sinapis.hello")
    return result


def main(argv=None):
    args = parser().parse_args(argv)
    for name, value in vars(args).items():
        if isinstance(value, Path):
            setattr(args, name, value.resolve())
    if not args.cli.is_file() or not 0 < args.timeout <= 21600:
        raise AcceptanceError("CLI file or timeout is invalid")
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
    args.evidence.mkdir(parents=True, exist_ok=False, mode=0o700)
    recorder = Recorder(args.cli, args.control_dir, args.evidence, args.mode)
    try:
        (resume_install if args.mode == "resume" else verify_guest)(args, recorder)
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
