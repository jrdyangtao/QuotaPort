"""Render the same asset combination and CSP digest as assets.go."""
import base64
import hashlib
from pathlib import Path


def document(panel):
    js = Path("ui/common.js").read_text() + Path("ui/cards.js").read_text() + Path("ui/remote.js").read_text() + Path("ui/" + ("panel" if panel else "app") + ".js").read_text()
    if not panel:
        js += Path("ui/pricing.js").read_text() + Path("ui/usage.js").read_text() + Path("ui/models.js").read_text()
    digest = base64.b64encode(hashlib.sha256(js.encode()).digest()).decode()
    html = Path("ui/" + ("panel" if panel else "index") + ".html").read_text()
    css = Path("ui/" + ("panel" if panel else "style") + ".css").read_text()
    if not panel:
        css += Path("ui/usage.css").read_text() + Path("ui/workspace.css").read_text() + Path("ui/models.css").read_text()
    css += Path("ui/cards.css").read_text() + Path("ui/remote.css").read_text()
    return html.replace("%%ICON%%", base64.b64encode(Path("ui/icon.png").read_bytes()).decode()).replace("%%APP%%", js).replace("%%STYLE%%", css).replace("%%HASH%%", digest)


