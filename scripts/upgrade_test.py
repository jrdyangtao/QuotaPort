"""End-to-end Sparkle test on a disposable Apple Silicon GitHub runner.

The test starts a down-versioned copy of the app in a fresh user profile.
It never installs to /Applications and never uses a signing secret.
"""
from pathlib import Path
import hashlib
import json
import os
import plistlib
import subprocess as sp
import tempfile
import time

if os.getenv("GITHUB_ACTIONS") != "true" or os.getenv("RUNNER_OS") != "macOS":
    raise SystemExit("Use the Test installed update workflow on macOS")


def run(*args, **kwargs):
    sp.run(args, check=True, **kwargs)


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def wait_for(condition, proc=None, seconds=90):
    for _ in range(seconds * 2):
        if proc and proc.poll() is not None:
            raise RuntimeError("App stopped before the expected checkpoint")
        if condition():
            return
        time.sleep(.5)
    raise RuntimeError("Timeout waiting for upgrade checkpoint")


root = Path.cwd()
metadata = json.loads(Path("release/version.json").read_text())
source = "https://github.com/jrdyangtao/QuotaPort/releases/latest/download/"
assets = Path("downloads")
assets.mkdir(exist_ok=True)
for file in ("appcast.xml", "QuotaPort-arm64.dmg"):
    run("curl", "-fsSL", "--retry", "3", source + file, "-o", assets / file)
run("go", "run", "./cmd/verify")

with tempfile.TemporaryDirectory(prefix="test-upgrade-", dir=root) as temp:
    base = Path(temp)
    mount = base / "mount"
    app = base / "QuotaPort.app"
    exe = app / "Contents/MacOS/QuotaPort"
    plist = app / "Contents/Info.plist"
    run("hdiutil", "attach", "-nobrowse", "-readonly", "-mountpoint", mount, assets / "QuotaPort-arm64.dmg")
    try:
        run("ditto", mount / app.name, app)
    finally:
        run("hdiutil", "detach", mount)
    expected = digest(exe)
    version = dict(version="2.0.0" if metadata["build"]==20 else "0.9.0", build=metadata["build"] - 1)
    info = plistlib.loads(plist.read_bytes())
    info.update(CFBundleVersion=str(version["build"]), CFBundleShortVersionString=version["version"])
    plist.write_bytes(plistlib.dumps(info))
    # Build with a test version and one diagnostic line. All update and
    # signature validation paths are those in the production code.
    fixture = base / "fixture"
    fixture.mkdir()
    (fixture / "version.json").write_text(json.dumps(version))
    src = Path("updates_darwin.go").read_text()
    anchor = 'postView(u.web, Fields{"event": "updates"'
    assert src.count(anchor) == 1
    (fixture / "updates.go").write_text(src.replace(anchor, 'log.Println("Upgrade checkpoint", u.Message)\n\t' + anchor))
    overlay = {"Replace": {str(root / "release/version.json"): str(fixture / "version.json"),
                           str(root / "updates_darwin.go"): str(fixture / "updates.go")}}
    (fixture / "overlay.json").write_text(json.dumps(overlay))
    run("go", "build", "-trimpath", "-buildvcs=false", "-overlay", fixture / "overlay.json",
        "-o", exe, ".", env=dict(os.environ, CGO_ENABLED="0", GOARCH="arm64"))
    assert digest(exe) != expected
    run("codesign", "--force", "--sign", "-", "--timestamp=none", app)
    run("codesign", "--verify", "--strict", "--deep", app)
    home = base / "home"
    support = home / "Library/Application Support/QuotaPort"
    support.mkdir(parents=True)
    prefs = support / "updates.json"
    prefs.write_text(json.dumps({"options": dict(startup=True, hours=0, download=True, onQuit=True)}))
    marker = support / "migration-probe"
    marker.write_text("retained")
    log = home / "Library/Logs/QuotaPort/launch.log"
    env = dict(os.environ, HOME=str(home), CFFIXED_USER_HOME=str(home))
    with sp.Popen([exe], env=env) as proc:
        try:
            wait_for(lambda: log.exists() and "更新已就绪，将在退出时安装" in log.read_text(), proc)
            time.sleep(2)
            print("Sparkle prepared the published update. Requesting normal termination.", flush=True)
            run("swift", "-e", f"import AppKit; _ = NSRunningApplication(processIdentifier:{proc.pid})?.terminate()")
            proc.wait(timeout=20)
        finally:
            if proc.poll() is None:
                proc.terminate()
                proc.wait(timeout=10)
    wait_for(lambda: exe.exists() and digest(exe) == expected)
    assert plistlib.loads(plist.read_bytes())["CFBundleVersion"] == str(metadata["build"])
    assert marker.read_text() == "retained" and json.loads(prefs.read_text())["options"]["onQuit"]
    run("codesign", "--verify", "--strict", "--deep", app)
    print("Upgraded executable equals published DMG. User profile retained.", flush=True)
    prefs.write_text(json.dumps({"options": dict(startup=False, hours=0)}))
    log.rename(home / "before.log")
    with sp.Popen([exe], env=env) as proc:
        try:
            wait_for(lambda: log.exists() and all(x in log.read_text() for x in
                ["Sparkle ready", "menu bar item created", "dashboard script started"]), proc, 30)
            print("Updated app launched successfully", flush=True)
        finally:
            if proc.poll() is None:
                proc.terminate()
                proc.wait(timeout=10)
