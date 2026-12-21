"""Run a packaged build in a fresh, offline profile on a macOS CI worker."""
import os
from pathlib import Path
import subprocess
import tempfile
import time


def smoke(app):
    with tempfile.TemporaryDirectory() as home:
        prefs = Path(home, "Library/Application Support/QuotaLens")
        prefs.mkdir(parents=True)
        (prefs / "updates.json").write_text('{"options":{"startup":false,"hours":0}}')
        env = dict(os.environ, HOME=home, CFFIXED_USER_HOME=home)
        log = Path(home, "Library/Logs/QuotaPort/launch.log")
        milestones = ["menu bar item created", "dashboard script started", "Sparkle ready"]
        with subprocess.Popen([app / "Contents/MacOS/QuotaPort"], env=env) as proc:
            try:
                for _ in range(80):
                    if proc.poll() is not None:
                        raise RuntimeError("Early exit during startup")
                    if log.exists() and all(m in log.read_text() for m in milestones):
                        print("AppKit, WebKit, status item and Sparkle ready")
                        return
                    time.sleep(.25)
                raise RuntimeError("Startup checkpoints did not complete")
            finally:
                if proc.poll() is None:
                    proc.terminate()
                    proc.wait(timeout=10)
