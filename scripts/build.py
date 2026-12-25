#!/usr/bin/env python3
"""Build Apple Silicon packages with native macOS tools."""
import hashlib
import json
import os
from pathlib import Path
import plistlib
import shutil
import struct
import subprocess
import sys
import tempfile


ROOT = Path(__file__).resolve().parents[1]
os.chdir(ROOT)
NAME = "QuotaPort"
metadata = json.loads(Path("release/version.json").read_text())
VERSION = metadata["version"]
BUILD = str(metadata["build"])
SPARKLE = "2.11.0"
SHA = "34940e60a4f8a0b1c3bcbb8a6ecc15a0708b55d0b667e9a3bfc732df354bb89e"
FEED = "https://github.com/jrdyangtao/QuotaPort/releases/latest/download/appcast.xml"
if sys.platform != "darwin":
    sys.exit("Package on macOS 13+ with Xcode Command Line Tools")
DEST = ROOT / "downloads"
DEST.mkdir(exist_ok=True)
ARCHIVE = DEST / (NAME + "-arm64.pkg")


def run(*args, **kwargs):
    subprocess.run(args, check=True, **kwargs)


def build_arm64(exe):
    env = dict(os.environ, CGO_ENABLED="0", GOOS="darwin", GOARCH="arm64")
    run("go", "build", "-buildvcs=false", "-trimpath", "-ldflags=-s -w",
        "-o", exe, ".", env=env)
    binary = exe.read_bytes()
    for asset in ("unified_bank.json", "fingerprint-core.mjs", "challenges.json"):
        if not (ROOT / "third_party/modeltrace" / asset).read_bytes() in binary:
            raise ValueError(f"Missing embedded ModelTrace asset: {asset}")
    if struct.unpack_from("<II", binary) != (0xfeedfacf, 0x100000c):
        raise ValueError("Expected a single Apple Silicon Mach-O")
    exe.chmod(0o755)


with tempfile.TemporaryDirectory() as tmp:
    base = Path(tmp)
    root = base / "root"
    app = root / (NAME + ".app")
    contents = app / "Contents"
    exe = contents / "MacOS" / NAME
    res = contents / "Resources"
    res.mkdir(parents=True)
    exe.parent.mkdir()
    build_arm64(exe)
    shutil.copyfile("docs/QuotaPort.icns", res / "QuotaPort.icns")
    shutil.copyfile("PUREGO-LICENSE", res / "PUREGO-LICENSE")
    shutil.copyfile("COMPRESS-LICENSE", res / "COMPRESS-LICENSE")
    shutil.copyfile("MODEL-MONITOR-NOTICES", res / "MODEL-MONITOR-NOTICES")
    shutil.copyfile("third_party/modeltrace/LICENSE", res / "MODELTRACE-LICENSE")
    info = dict(CFBundleName=NAME, CFBundleDisplayName=NAME, CFBundleExecutable=NAME,
                CFBundleIdentifier="com.gitlab.yangtao2.quotalens",
                CFBundleInfoDictionaryVersion="6.0", CFBundlePackageType="APPL",
                CFBundleIconFile="QuotaPort.icns", CFBundleShortVersionString=VERSION,
                CFBundleVersion=BUILD, SUFeedURL=FEED,
                SUPublicEDKey=Path("release/public-key.txt").read_text().strip(),
                SUEnableAutomaticChecks=False, SUAllowsAutomaticUpdates=True,
                SUAutomaticallyUpdate=False, SUEnableJavaScript=False,
                SUAllowsPackageUpdates=False, SUVerifyUpdateBeforeExtraction=True,
                SURequireSignedFeed=True, SURequireFeedBundleIdentifier=True,
                SUAllowsKeyRotationBeforeExtraction=False,
                LSUIElement=True, LSMinimumSystemVersion="13.0",
                NSHighResolutionCapable=True, NSPrincipalClass="NSApplication")
    (contents / "Info.plist").write_bytes(plistlib.dumps(info))
    identifier = info["CFBundleIdentifier"] + ".pkg"
    distribution = base / "Distribution"
    distribution.write_text(f"""<?xml version="1.0" encoding="utf-8"?>
<installer-gui-script minSpecVersion="2">
  <title>{NAME} {VERSION}</title>
  <options customize="never" require-scripts="false" hostArchitectures="arm64"/>
  <domains enable_localSystem="true" enable_currentUserHome="false" enable_anywhere="false"/>
  <volume-check><allowed-os-versions><os-version min="13.0"/></allowed-os-versions></volume-check>
  <choices-outline><line choice="default"><line choice="app"/></line></choices-outline>
  <choice id="default"/>
  <choice id="app" visible="false" title="{NAME}"><pkg-ref id="{identifier}"/></choice>
  <pkg-ref id="{identifier}" version="{VERSION}" auth="Root" onConclusion="none">#Application.pkg</pkg-ref>
</installer-gui-script>
""")
    archive = base / "Sparkle.tar.xz"
    if local_sdk := os.getenv("SPARKLE_ARCHIVE"):
        shutil.copyfile(local_sdk, archive)
    else:
        run("curl", "--fail", "--location", "--retry", "3", "--proto", "=https", "-o", archive,
            f"https://github.com/sparkle-project/Sparkle/releases/download/{SPARKLE}/Sparkle-{SPARKLE}.tar.xz")
    if hashlib.sha256(archive.read_bytes()).hexdigest() != SHA:
        raise ValueError("Unexpected Sparkle archive")
    sdk = base / "sparkle"
    sdk.mkdir()
    run("tar", "xf", archive, "-C", sdk)
    shutil.copyfile(sdk / "LICENSE", res / "SPARKLE-LICENSE")
    framework = contents / "Frameworks" / "Sparkle.framework"
    framework.parent.mkdir()
    run("ditto", "--arch", "arm64", sdk / framework.name, framework)
    version = framework / "Versions" / "B"
    for child in ("Headers", "Modules", "PrivateHeaders"):
        if (framework / child).is_symlink():
            (framework / child).unlink()
        shutil.rmtree(version / child, ignore_errors=True)
    for entry in [root, *root.rglob("*")]:
        if not entry.is_symlink():
            entry.chmod(0o755 if entry.is_dir() or entry.stat().st_mode & 0o111 else 0o644)
    for bundle in [*sorted((version / "XPCServices").glob("*.xpc")), version / "Autoupdate",
                   version / "Updater.app", framework, app]:
        run("codesign", "--force", "--sign", "-", "--timestamp=none", bundle)
    run("codesign", "--verify", "--strict", "--deep", "--verbose=2", app)
    for binary in [exe, version / "Sparkle", version / "Autoupdate",
                   *version.glob("*.app/Contents/MacOS/*"),
                   *version.glob("XPCServices/*.xpc/Contents/MacOS/*")]:
        if subprocess.check_output(["lipo", "-archs", binary]).strip() != b"arm64":
            raise ValueError(f"Expected only arm64 in {binary.name}")
    if os.getenv("GITHUB_ACTIONS") == "true":
        from smoke import smoke
        smoke(app)
    run("pkgbuild", "--analyze", "--root", root, base / "components.plist")
    components = plistlib.loads((base / "components.plist").read_bytes())
    for component in components:
        component["BundleIsRelocatable"] = False
    (base / "components.plist").write_bytes(plistlib.dumps(components))
    run("pkgbuild", "--root", root, "--install-location", "/Applications",
        "--component-plist", base / "components.plist",
        "--identifier", identifier, "--version", VERSION, "--ownership", "recommended",
        base / "Application.pkg")
    run("productbuild", "--distribution", distribution, "--package-path", base,
        base / "Installer.pkg")
    shutil.copyfile(base / "Installer.pkg", ARCHIVE)
    run("pkgutil", "--expand", ARCHIVE, base / "inspection")
    dmg = ARCHIVE.with_suffix(".dmg")
    run("hdiutil", "create", "-ov", "-fs", "HFS+", "-format", "UDZO", "-volname", NAME,
        "-srcfolder", root, dmg)
    run("hdiutil", "verify", dmg)

with (DEST / "SHA256SUMS").open("w") as out:
    for artifact in [ARCHIVE, dmg]:
        print(hashlib.sha256(artifact.read_bytes()).hexdigest(), artifact.name, sep="  ", file=out)
