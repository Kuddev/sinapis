"""Check exact upstream sources in scratch space and execute the patched Swift paths."""
import argparse
import hashlib
from pathlib import Path
import shutil
import sys
import subprocess
import tempfile

HERE = Path(__file__).resolve().parent
PATCHES = HERE.parent


def apply(name, source, dst):
    dst.mkdir()
    for line in (PATCHES / (name + ".sha256")).read_text().splitlines():
        digest, filename = line.split()
        data = (source / filename).read_bytes()
        if hashlib.sha256(data).hexdigest() != digest:
            raise ValueError(f"unexpected input {filename}")
        (dst / filename).parent.mkdir(parents=True, exist_ok=True)
        (dst / filename).write_bytes(data)
    subprocess.run(["git", "apply", "--whitespace=error-all", str(PATCHES / (name + "-launch.patch"))],
                   cwd=dst, check=True)


def section(text, start, end):
    i = text.index(start)
    return text[i:text.index(end, i)]


def fixture(icli, vphone):
    system = (icli / "IcliSystem/Apps.swift").read_text()
    apps = (icli / "IcliKit/Apps/Apps.swift").read_text()
    launch = (icli / "IcliLaunch/Launch.swift").read_text()
    guest = (vphone / "VPhoneDaemon/Daemon/GuestAPI.swift").read_text()
    code = (
        section(launch, "private final class FocusRead", "public func frontmostApp")
        + section(system, "public func registeredApplication", "/// LaunchServices' registrations")
        + section(apps, "private func liveApplicationPIDs", "public func runningApps")
        + section(apps, "public func killApp", "/// Installs a .deb")
        + launch[launch.index("public func launchApp("):]
        + "\nenum Guest {\n"
        + section(guest, "    private static func launchWithEvidence", "        case .deviceSnapshot:")
        + section(guest, "        case .appsLaunch:", "        case .appsUninstall:")
        + section(guest, "        case .appsForeground:", "        case .appsOpenUrl:")
        + "        }\n    }\n}\n"
    )
    for forbidden in ("listApps(", "runningApps(", "searchApps(", "appInfo(", "machOInfo("):
        if forbidden in code:
            raise ValueError(f"catalog or signature scan in launch path: {forbidden}")
    if code.count("Darwin.kill(") != 1:
        raise ValueError("review signal fixture")
    code = code.replace("Darwin.kill(", "fixtureSignal(")
    return (HERE / "launch.swift").read_text().replace("// INSERT_GUEST_CODE", code)


def device_fixture(vphone):
    daemon = vphone / "VPhoneDaemon/Daemon"
    wire = (daemon / "APIWire.swift").read_text()
    handler = (daemon / "GuestHyperTextHandler.swift").read_text()
    health = (daemon / "GuestHealthCheck.swift").read_text()
    job = handler[handler.index("private final class HTTPJob:"):]
    delay = "timeout: .seconds(15), maximumWaiters: 8"
    if job.count(delay) != 1:
        raise ValueError("review full snapshot budget")
    job = job.replace(delay, "timeout: .milliseconds(250), maximumWaiters: 8")
    code = health + "\n" + section(wire, "struct APIReply:", "final class APIEventHub:") + job
    return (HERE / "device.swift").read_text().replace("// INSERT_DEVICE_CODE", code)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("icli", type=Path)
    parser.add_argument("vphone", type=Path)
    parser.add_argument("--frontend", default=shutil.which("swift-frontend") or "swift-frontend")
    opt = parser.parse_args()
    with tempfile.TemporaryDirectory() as tmp:
        work = Path(tmp)
        apply("icli", opt.icli, work / "icli")
        apply("vphone", opt.vphone, work / "vphone")
        test = work / "main.swift"
        for program in (fixture(work / "icli/Sources", work / "vphone"), device_fixture(work / "vphone")):
            test.write_text(program)
            sdk = []
            if sys.platform == "darwin":
                sdk = ["-sdk", subprocess.check_output(["xcrun", "--sdk", "macosx", "--show-sdk-path"], text=True).strip()]
            subprocess.run([opt.frontend, *sdk, "-swift-version", "5", "-interpret", str(test)], check=True)


if __name__ == "__main__":
    main()
