"""Fetch immutable upstream commits into a new scratch directory and bind Xcode to local icli."""
import argparse
import json
from pathlib import Path
import subprocess

HERE = Path(__file__).resolve().parent
VPHONE = "1316940501398ea279f960ee7d838f93885730d4"
ICLI = "bd25a1d08ce951e10ac4ee572f432550525bd353"


def checkout(path, repo, revision, folders):
    def git(*args):
        subprocess.run(["git", *args], cwd=path, check=True)

    path.mkdir()
    git("init", "-q")
    git("remote", "add", "origin", f"https://github.com/{repo}.git")
    git("fetch", "-q", "--filter=blob:none", "--depth=1", "origin", revision)
    git("sparse-checkout", "set", "--cone", *folders)
    git("checkout", "-q", "--detach", revision)
    subprocess.run(["shasum", "-a", "256", "-c", HERE / (path.name + ".sha256")], cwd=path, check=True)
    git("apply", "--check", "--whitespace=error-all", HERE / (path.name + "-launch.patch"))


def prepare(root, frontend):
    icli, vphone = root / "icli", root / "vphone"
    checkout(icli, "owngoal-dev/icli", ICLI, ["Sources", "Resources", "scripts"])
    checkout(vphone, "Lakr233/vphone-cli", VPHONE, ["VPhoneDaemon", "VPhoneExecutable/VPhoneCommand", "VPhoneGuestComponents"])
    if frontend:
        subprocess.run(["python3", HERE / "tests/check.py", icli, vphone, "--frontend", frontend], check=True)
    for path in (icli, vphone):
        subprocess.run(["git", "apply", "--whitespace=error-all", HERE / (path.name + "-launch.patch")],
                       cwd=path, check=True)

    project = vphone / "VPhoneDaemon/VPhoneDaemon.xcodeproj"
    resolved = project / "project.xcworkspace/xcshareddata/swiftpm/Package.resolved"
    pins = json.loads(resolved.read_text())["pins"]
    if [p["state"]["revision"] for p in pins if p["identity"] == "icli"] != [ICLI]:
        raise ValueError("unexpected icli revision")
    # Keep the object ID of both linked products. Never build an unmodified
    # registry checkout in place of the local IcliKit and IcliSystem sources.
    pbx = project / "project.pbxproj"
    text = pbx.read_text()
    begin = text.index('isa = XCRemoteSwiftPackageReference;\n\t\t\trepositoryURL = "https://github.com/owngoal-dev/icli.git";')
    end = text.index("\n\t\t};", begin)
    text = text[:begin] + 'isa = XCLocalSwiftPackageReference;\n\t\t\trelativePath = "../../icli";' + text[end:]
    text = text.replace('XCRemoteSwiftPackageReference "icli"', 'XCLocalSwiftPackageReference "icli"')
    pbx.write_text(text)
    (root / "revisions.txt").write_text(f"vphone {VPHONE}\nicli {ICLI}\n")


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("root", type=Path)
    parser.add_argument("--frontend")
    args = parser.parse_args()
    prepare(args.root.resolve(), args.frontend)
