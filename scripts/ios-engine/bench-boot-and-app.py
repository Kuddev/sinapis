#!/usr/bin/env python3
"""Seconds-level end-to-end profiler for Sinapis iOS boot, Quick Boot, and App launch.

Collects hard wall-clock milestones, QMP x-query-jit TB stats (count, generated
code bytes, flush count), engine.log GPU reset counts, host CPU steal %, and
vphoned guest-side launch milestones into a single JSON + human-readable report.
"""

from __future__ import annotations

import argparse
import json
import re
import socket
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path
from typing import Any


GPU_RESET_PATTERN = re.compile(
    r"(gpu\s+restart|restart\s+request|apple[-_ ]gfx.*reset|watchdog.*timeout|reims.*reset)",
    re.IGNORECASE,
)


def read_proc_stat() -> tuple[int, int]:
    """Return (total_jiffies, steal_jiffies) from /proc/stat on Linux."""
    stat_path = Path("/proc/stat")
    if not stat_path.exists():
        return 0, 0
    for line in stat_path.read_text(encoding="utf-8", errors="ignore").splitlines():
        if line.startswith("cpu "):
            fields = [int(x) for x in line.split()[1:]]
            total = sum(fields)
            steal = fields[7] if len(fields) > 7 else 0
            return total, steal
    return 0, 0


def steal_percent(start: tuple[int, int], end: tuple[int, int]) -> float | None:
    dt = end[0] - start[0]
    if dt <= 0:
        return None
    return round((end[1] - start[1]) * 100.0 / dt, 2)


def count_gpu_resets(engine_log: Path | None) -> int:
    if engine_log is None or not engine_log.exists():
        return 0
    count = 0
    with engine_log.open("r", encoding="utf-8", errors="ignore") as f:
        for line in f:
            if GPU_RESET_PATTERN.search(line):
                count += 1
    return count


def parse_qmp_endpoint(qmp_addr: str) -> tuple[str, int] | None:
    raw = qmp_addr.strip()
    if not raw:
        return None
    if "://" not in raw:
        raw = "tcp://" + raw
    parsed = urllib.parse.urlparse(raw)
    if not parsed.hostname or parsed.port is None:
        return None
    return parsed.hostname, parsed.port


def qmp_command(
    host: str,
    port: int,
    execute: str,
    arguments: dict[str, Any] | None = None,
    timeout: float = 10.0,
) -> Any:
    deadline = time.monotonic() + max(0.1, timeout)

    def remaining() -> float:
        rem = deadline - time.monotonic()
        if rem <= 0:
            raise TimeoutError(f"QMP timed out during {execute}")
        return rem

    with socket.create_connection((host, port), timeout=remaining()) as sock:
        with sock.makefile("r", encoding="utf-8", errors="replace") as reader:
            sock.settimeout(remaining())
            greeting_line = reader.readline()
            if not greeting_line:
                raise RuntimeError("QMP closed before greeting")
            greeting = json.loads(greeting_line)
            if not isinstance(greeting, dict) or "QMP" not in greeting:
                raise RuntimeError(f"Invalid QMP greeting: {greeting_line.strip()}")

            def send(obj: dict[str, Any]) -> dict[str, Any]:
                sock.settimeout(remaining())
                sock.sendall((json.dumps(obj) + "\n").encode("utf-8"))
                while True:
                    sock.settimeout(remaining())
                    line = reader.readline()
                    if not line:
                        raise RuntimeError(f"QMP closed waiting for {obj.get('execute')}")
                    msg = json.loads(line)
                    if "event" in msg:
                        continue
                    if "error" in msg:
                        raise RuntimeError(f"QMP error: {msg['error']}")
                    return msg

            send({"execute": "qmp_capabilities"})
            payload: dict[str, Any] = {"execute": execute}
            if arguments is not None:
                payload["arguments"] = arguments
            return send(payload).get("return")


def query_jit(qmp_addr: str | None) -> dict[str, Any]:
    if not qmp_addr:
        return {}
    endpoint = parse_qmp_endpoint(qmp_addr)
    if endpoint is None:
        return {"error": f"invalid QMP address: {qmp_addr}"}
    host, port = endpoint
    try:
        raw = qmp_command(host, port, "x-query-jit", timeout=5.0)
    except Exception as exc:
        return {"error": str(exc)}
    if isinstance(raw, dict) and isinstance(raw.get("human-readable-text"), str):
        text = raw["human-readable-text"]
    elif isinstance(raw, str):
        text = raw
    else:
        return {"error": f"unexpected x-query-jit payload: {type(raw).__name__}"}

    stats: dict[str, Any] = {}
    for key, pattern in (
        ("tb_count", r"TB count\s+(\d+)"),
        ("tb_flush_count", r"TB flush count\s+(\d+)"),
        ("gen_code_bytes", r"gen code size\s+(\d+)"),
    ):
        m = re.search(pattern, text)
        if m:
            stats[key] = int(m.group(1))
    if "gen_code_bytes" in stats:
        stats["gen_code_mib"] = round(stats["gen_code_bytes"] / (1024 * 1024), 2)
    return stats


def http_json(endpoint: str, path: str, body: dict[str, Any] | None = None, timeout: float = 120.0) -> tuple[float, Any]:
    url = endpoint.rstrip("/") + path
    data = json.dumps(body).encode("utf-8") if body is not None else None
    headers = {"Content-Type": "application/json"} if data is not None else {}
    req = urllib.request.Request(url, data=data, headers=headers, method="POST" if data is not None else "GET")
    t0 = time.monotonic()
    # 本机 vphoned 的健康和 RPC 请求不能送给系统代理，否则会把代理的 502 当成客体故障。
    open_url = urllib.request.urlopen
    if urllib.parse.urlsplit(endpoint).hostname in {"localhost", "127.0.0.1", "::1"}:
        open_url = urllib.request.build_opener(urllib.request.ProxyHandler({})).open
    with open_url(req, timeout=timeout) as resp:
        raw = resp.read()
    elapsed = round(time.monotonic() - t0, 3)
    return elapsed, json.loads(raw.decode("utf-8")) if raw else {}


def measure_app_launch(
    endpoint: str,
    bundle_id: str,
    qmp_addr: str | None,
    engine_log: Path | None,
    sinapisctl: str | None,
    timeout: float,
) -> dict[str, Any]:
    jit_before = query_jit(qmp_addr)
    resets_before = count_gpu_resets(engine_log)
    stat_before = read_proc_stat()
    t0 = time.monotonic()

    result: dict[str, Any] = {"bundle_id": bundle_id}
    if sinapisctl:
        proc = subprocess.run(
            [sinapisctl, "ios", "launch", "--endpoint", endpoint, "--timings", bundle_id],
            capture_output=True,
            text=True,
            timeout=timeout,
            check=False,
        )
        result["wall_s"] = round(time.monotonic() - t0, 3)
        result["exit_code"] = proc.returncode
        result["stderr_timings"] = [ln for ln in proc.stderr.splitlines() if ln.strip()]
        try:
            result["response"] = json.loads(proc.stdout)
        except Exception:
            result["stdout"] = proc.stdout.strip()
    else:
        rpc_req = {"id": 1, "method": "apps.launch", "params": {"bundle_id": bundle_id}}
        elapsed, payload = http_json(endpoint, "/v1/rpc", rpc_req, timeout=timeout)
        result["wall_s"] = elapsed
        result["response"] = payload
        if isinstance(payload, dict) and payload.get("error"):
            result["rpc_error"] = payload["error"]

    jit_after = query_jit(qmp_addr)
    resets_after = count_gpu_resets(engine_log)
    stat_after = read_proc_stat()

    result["steal_pct"] = steal_percent(stat_before, stat_after)
    result["gpu_resets_delta"] = resets_after - resets_before
    result["jit_before"] = jit_before
    result["jit_after"] = jit_after
    if "tb_flush_count" in jit_before and "tb_flush_count" in jit_after:
        result["tb_flush_delta"] = jit_after["tb_flush_count"] - jit_before["tb_flush_count"]
    if "tb_count" in jit_before and "tb_count" in jit_after:
        result["tb_count_delta"] = jit_after["tb_count"] - jit_before["tb_count"]
    return result


def wait_health(endpoint: str, timeout: float) -> float:
    parsed = urllib.parse.urlparse(endpoint)
    if parsed.scheme not in ("http", "https") or not parsed.netloc:
        raise ValueError(f"invalid bridge endpoint URL: {endpoint}")
    t0 = time.monotonic()
    deadline = t0 + max(0.1, timeout)
    while time.monotonic() < deadline:
        per_req = min(5.0, max(0.1, deadline - time.monotonic()))
        try:
            _, payload = http_json(endpoint, "/v1/health", timeout=per_req)
            if isinstance(payload, dict) and (payload.get("ok") is True or payload.get("status") == "ok"):
                return round(time.monotonic() - t0, 3)
        except (urllib.error.URLError, TimeoutError, OSError, json.JSONDecodeError):
            pass
        sleep_s = min(0.5, max(0.0, deadline - time.monotonic()))
        if sleep_s <= 0:
            break
        time.sleep(sleep_s)
    raise TimeoutError(f"{endpoint}/v1/health did not become healthy within {timeout}s")


def main() -> int:
    ap = argparse.ArgumentParser(description="Profile Sinapis iOS boot/warm-boot/app-launch in seconds")
    ap.add_argument("--endpoint", required=True, help="Guest vphoned HTTP bridge endpoint, e.g. http://127.0.0.1:33301")
    ap.add_argument("--qmp", default="", help="Optional QMP tcp://host:port for x-query-jit")
    ap.add_argument("--engine-log", default="", help="Optional path to engine.log for GPU reset counting")
    ap.add_argument("--bundle-id", default="io.github.kuddev.pebrel.ios", help="Bundle ID to benchmark")
    ap.add_argument("--sinapisctl", default="", help="Optional sinapisctl binary for --timings launch breakdown")
    ap.add_argument("--timeout", type=float, default=120.0, help="Per-phase timeout in seconds")
    ap.add_argument("--wait-ready", action="store_true", help="Wait for /v1/health before launching app")
    ap.add_argument("--repeat", type=int, default=1, help="Number of launch iterations")
    ap.add_argument("--out", default="", help="Optional JSON output file")
    args = ap.parse_args()

    engine_log = Path(args.engine_log) if args.engine_log else None
    report: dict[str, Any] = {
        "timestamp": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        "endpoint": args.endpoint,
        "bundle_id": args.bundle_id,
    }

    if args.wait_ready:
        report["health_ready_s"] = wait_health(args.endpoint, args.timeout)

    runs = []
    for idx in range(args.repeat):
        run = measure_app_launch(
            args.endpoint,
            args.bundle_id,
            args.qmp or None,
            engine_log,
            args.sinapisctl or None,
            args.timeout,
        )
        run["iteration"] = idx + 1
        runs.append(run)
        print(
            f"[iter {idx + 1}] wall={run.get('wall_s')}s "
            f"tb_flush_delta={run.get('tb_flush_delta')} "
            f"gpu_resets_delta={run.get('gpu_resets_delta')} "
            f"steal={run.get('steal_pct')}%",
            file=sys.stderr,
        )
    report["runs"] = runs

    serialized = json.dumps(report, indent=2, ensure_ascii=False)
    if args.out:
        Path(args.out).write_text(serialized + "\n", encoding="utf-8")
    print(serialized)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
