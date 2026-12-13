#!/usr/bin/env python3
"""Exercise the combined Apple-PV snapshot callbacks against the pinned reims-vgpu root lifecycle."""
import os
from pathlib import Path
import re
import subprocess
import tempfile


HERE = Path(__file__).resolve().parent
PATCH_DIR = HERE.parent / "patches"
APPLE_GFX_PATCHES = [
    "0010-apple-gfx-live-snapshot.patch",
    "0076-release-apple-gfx-root-before-restoring-fifo.patch",
    "windows-apple-gfx-preserve-pause.patch",
    "x-platform-apple-gfx-snapshot.patch",
    "x-platform-apple-gfx-unwatched-cursor.patch",
    "x-platform-apple-gfx-vmstate-iosurface.patch",
    "z-apple-gfx-defer-restored-resume.patch",
]


def parse_file_hunks(patch_text: str, target_file: str):
    """Yield lists of (tag, line) for hunks targeting target_file."""
    in_file = False
    hunk = None
    for raw in patch_text.splitlines(keepends=True):
        if raw.startswith("diff --git "):
            if hunk is not None:
                yield hunk
                hunk = None
            in_file = raw.rstrip().endswith(f" b/{target_file}")
        elif not in_file:
            continue
        elif raw.startswith("@@ "):
            if hunk is not None:
                yield hunk
            hunk = []
        elif hunk is not None and raw[:1] in (" ", "+", "-"):
            hunk.append((raw[0], raw[1:]))
        elif hunk is not None and raw in ("\n", "\r\n"):
            hunk.append((" ", "\n"))
    if hunk is not None:
        yield hunk


def apply_matching_hunks(lines: list[str], patch_text: str, target_file: str) -> list[str]:
    """Apply every hunk for target_file whose pre-image appears inside the extracted snippet."""
    for hunk in parse_file_hunks(patch_text, target_file):
        pre = [line for tag, line in hunk if tag in (" ", "-")]
        post = [line for tag, line in hunk if tag in (" ", "+")]
        if not pre:
            continue
        found = None
        for i in range(0, len(lines) - len(pre) + 1):
            if lines[i:i + len(pre)] == pre:
                found = i
                break
        if found is None:
            # Skip hunks outside the extracted callback region (e.g., headers, realize/finalize).
            continue
        lines = lines[:found] + post + lines[found + len(pre):]
    return lines


def main():
    base_patch = (PATCH_DIR / APPLE_GFX_PATCHES[0]).read_text(encoding="utf-8")
    start = base_patch.index("+void apple_gfx_drain(")
    end = base_patch.index("+static const VMStateDescription vmstate_apple_display", start)
    # Prepend set_mode's closing lines so pause/x-platform hunks match context.
    gfx_c = [
        "    sinapis_display_mode(d->sinapis_display, width, height);\n",
        "}\n",
        "\n",
    ] + [line[1:] for line in base_patch[start:end].splitlines(keepends=True)] + [
        "static const VMStateDescription vmstate_apple_display = {\n",
    ]

    start = base_patch.index("static void apple_gfx_mmio_reset(")
    end = base_patch.index("+static const VMStateDescription vmstate_apple_gfx_mmio", start)
    signature, *body = base_patch[start:end].splitlines(keepends=True)
    mmio_c = [signature] + [line[1:] for line in body if not line.startswith("-")] + [
        "static const VMStateDescription vmstate_apple_gfx_mmio = {\n",
    ]

    for name in APPLE_GFX_PATCHES[1:]:
        text = (PATCH_DIR / name).read_text(encoding="utf-8")
        gfx_c = apply_matching_hunks(gfx_c, text, "hw/display/apple-gfx.c")
        mmio_c = apply_matching_hunks(mmio_c, text, "hw/display/apple-gfx-mmio.c")

    # Drop the leading set_mode closing lines and trailing VMStateDescription sentinel lines.
    assert gfx_c[1].strip() == "}"
    assert gfx_c[-1].startswith("static const VMStateDescription vmstate_apple_display")
    assert mmio_c[-1].startswith("static const VMStateDescription vmstate_apple_gfx_mmio")
    gfx_c = gfx_c[2:-1]
    mmio_c = mmio_c[:-1]

    # Sanity check that the combined patches actually applied into the extracted callbacks.
    combined = "".join(gfx_c + ["\n"] + mmio_c)
    for marker in ("apple_gfx_unpause", "apple_gfx_precopy", "apple_gfx_prepare_resume", "resume_pending"):
        if marker not in combined:
            raise SystemExit(f"Expected combined callback marker missing: {marker}")

    with tempfile.TemporaryDirectory() as tmp:
        inc = Path(tmp) / "callbacks.inc"
        inc.write_text(combined, encoding="utf-8")
        binary = Path(tmp) / "apple-gfx-snapshot"
        subprocess.run([os.environ.get("CC", "cc"), "-std=c11", "-Wall", "-Werror",
                        "-I", tmp, HERE / "apple-gfx-snapshot.c", "-o", binary], check=True)
        subprocess.run([binary], check=True)


if __name__ == "__main__":
    main()
