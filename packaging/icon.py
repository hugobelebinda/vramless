"""Draws the app's icons from the logo, each size from the vector.

Usage, from the repository's root: python packaging/icon.py <path of Chrome>

Needs Pillow. It writes internal/app/window/Vramless.icns (macOS: the shape takes
824 of 1024, as Apple's own icons do), the 256 px vramless.png of Windows and
Linux, and packaging/windows/vramless.ico, the setup program's. The programs' own icon on Windows is made from that one (PLAN.md, Phase 11F).
"""
import base64
import io
import pathlib
import struct
import subprocess
import sys
import tempfile

from PIL import Image

LOGO = pathlib.Path("internal/app/ui/logo.svg")  # its shape is 56 of 64
APP = pathlib.Path("internal/app/window")
NOTIFY = pathlib.Path("internal/notify/windows")


def draw(chrome, share, px=2048):
    """The logo on nothing, its shape as wide as share of the picture."""
    side = px * share * 64 / 56
    at = (px - side) / 2
    svg = base64.b64encode(LOGO.read_bytes()).decode()
    with tempfile.TemporaryDirectory(ignore_cleanup_errors=True) as tmp:
        page, shot = pathlib.Path(tmp, "icon.html"), pathlib.Path(tmp, "icon.png")
        page.write_text(
            f'<body style="margin:0;overflow:hidden"><img style="position:absolute;left:{at}px;top:{at}px;'
            f'width:{side}px;height:{side}px" src="data:image/svg+xml;base64,{svg}">', encoding="utf-8")
        subprocess.run([chrome, "--headless=new", "--hide-scrollbars", "--force-device-scale-factor=1",
                        "--default-background-color=00000000", f"--user-data-dir={tmp}/profile",
                        f"--window-size={px},{px}", f"--screenshot={shot}", page.as_uri()],
                       check=True, capture_output=True)
        return Image.open(shot).convert("RGBA").crop((0, 0, px, px))


def png(image, size):
    out = io.BytesIO()
    image.resize((size, size), Image.LANCZOS).save(out, "PNG", optimize=True)
    return out.getvalue()


def icns(image):
    sizes = [("icp4", 16), ("icp5", 32), ("ic11", 32), ("ic12", 64), ("ic07", 128),
             ("ic13", 256), ("ic08", 256), ("ic14", 512), ("ic09", 512), ("ic10", 1024)]
    body = b""
    for kind, size in sizes:
        data = png(image, size)
        body += kind.encode() + struct.pack(">I", len(data) + 8) + data
    return b"icns" + struct.pack(">I", len(body) + 8) + body


def ico(image):
    sizes = [16, 24, 32, 48, 64, 256]
    pngs = [png(image, size) for size in sizes]
    head, at = struct.pack("<HHH", 0, 1, len(sizes)), 6 + 16 * len(sizes)
    for size, data in zip(sizes, pngs):
        head += struct.pack("<BBBBHHII", size % 256, size % 256, 0, 0, 1, 32, len(data), at)
        at += len(data)
    return head + b"".join(pngs)


chrome = sys.argv[1]
(APP / "Vramless.icns").write_bytes(icns(draw(chrome, 824 / 1024)))
flat = draw(chrome, 228 / 256)
pathlib.Path("packaging/windows/vramless.ico").write_bytes(ico(flat))
small = png(flat, 256)
(APP / "vramless.png").write_bytes(small)
(NOTIFY / "vramless.png").write_bytes(small)
