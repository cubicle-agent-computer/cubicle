"""Render a demo transcript (from drive.py) to an MP4: captions, a terminal pane, title and
end cards. Pure PIL frames piped to ffmpeg.  Usage: render.py transcript.json out.mp4"""
import json, subprocess, sys, textwrap
from PIL import Image, ImageDraw, ImageFont

SRC, OUT = sys.argv[1:3]
W, H, FPS = 1280, 720, 20
MONO = "/usr/share/fonts/truetype/dejavu/DejaVuSansMono.ttf"
MONO_B = "/usr/share/fonts/truetype/dejavu/DejaVuSansMono-Bold.ttf"
SANS = "/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf"
SANS_B = "/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf"
f_term, f_term_b = ImageFont.truetype(MONO, 16), ImageFont.truetype(MONO_B, 16)
f_cap, f_badge = ImageFont.truetype(SANS, 24), ImageFont.truetype(SANS_B, 14)
f_title, f_sub, f_small = ImageFont.truetype(SANS_B, 54), ImageFont.truetype(SANS, 26), ImageFont.truetype(SANS, 18)

BG, PANEL, FG, MUTED = (17, 17, 20), (28, 28, 33), (232, 232, 235), (150, 150, 160)
RED, GREEN, AMBER, BLUE = (248, 113, 113), (74, 222, 128), (251, 191, 36), (125, 175, 255)
BADGES = {"agent": ("AGENT", BLUE), "cubicle": ("CUBICLE", GREEN), "operator": ("SECURITY LEAD", AMBER)}
LINE_H, COLS, MAXLINES = 21, 112, 24
TOP = 150  # terminal pane starts here

t = json.load(open(SRC))
ff = subprocess.Popen(["ffmpeg", "-y", "-loglevel", "error", "-f", "rawvideo", "-pix_fmt", "rgb24", "-s", f"{W}x{H}",
                       "-r", str(FPS), "-i", "-", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-crf", "20",
                       "-movflags", "+faststart", OUT], stdin=subprocess.PIPE)
frames = 0


def emit(img, seconds):
    global frames
    b = img.tobytes()
    for _ in range(max(1, int(seconds * FPS))):
        ff.stdin.write(b)
        frames += 1


def clean(s):
    # Emoji aren't in the mono font: map them to glyphs it has.
    return s.replace("🔴", "●").replace("✅", "●").replace("⚠", "▲").replace("->", "→")


def color(line):
    l = line.lower()
    if "flagged" in l or "✗" in line or "failed" in l or "exit 1" in l or "403" in l or "unverified" in l and "▲" in line:
        return RED if "unverified" not in l else AMBER
    if "verified" in l or "✓" in line or "passed" in l or "ready in" in l or "cut in" in l:
        return GREEN
    if "stale" in l or "▲" in line:
        return AMBER
    return FG


def wrap(text):
    out = []
    for raw in clean(text).split("\n"):
        out += textwrap.wrap(raw, COLS, subsequent_indent="    ", replace_whitespace=False) or [""]
    if len(out) > MAXLINES:
        out = out[:MAXLINES - 1] + ["…"]
    return out


def base(step, idx, total):
    img = Image.new("RGB", (W, H), BG)
    d = ImageDraw.Draw(img)
    name, col = BADGES[step["actor"]]
    bw = d.textlength(name, font=f_badge) + 20
    d.rounded_rectangle([40, 28, 40 + bw, 52], 6, fill=col)
    d.text((50, 31), name, font=f_badge, fill=BG)
    d.text((40 + bw + 14, 30), f"{idx}/{total}", font=f_badge, fill=MUTED)
    y = 64
    for line in textwrap.wrap(step["caption"], 88)[:2]:
        d.text((40, y), line, font=f_cap, fill=FG)
        y += 32
    d.rounded_rectangle([30, TOP - 12, W - 30, H - 24], 10, fill=PANEL)
    d.text((W - 300, H - 20), "real outputs · scripted agent steps", font=ImageFont.truetype(SANS, 12), fill=MUTED)
    return img, d


def card(lines, seconds):
    img = Image.new("RGB", (W, H), BG)
    d = ImageDraw.Draw(img)
    y = 210
    for text, font, col in lines:
        for l in textwrap.wrap(text, {f_title: 40, f_sub: 70}.get(font, 100)):
            d.text((90, y), l, font=font, fill=col)
            y += font.size + 14
        y += 10
    emit(img, seconds)


card([("Cubicle", f_title, FG),
      ("Every agent gets its own computer. You see everything it does.", f_sub, FG),
      (f"A run recorded {t['recorded']} on {t.get('where', 'a local cluster')}: real sandboxes, real network proxy, real outputs. "
       "The agent's steps are scripted through the same MCP tools Claude Code uses; no model is choosing them.", f_small, MUTED)], 6)

steps = t["steps"]
for i, s in enumerate(steps, 1):
    img, d = base(s, i, len(steps))
    x0, y0 = 50, TOP + 4
    cmd = clean(s["cmd"])
    prompt = "" if s["actor"] == "agent" and s["cmd"] == "agent says" else "$ "
    # Type the command.
    shown = 0
    step_chars = max(2, len(cmd) // int(FPS * 1.2) + 1)
    while shown < len(cmd):
        shown = min(len(cmd), shown + step_chars)
        f = img.copy()
        ImageDraw.Draw(f).text((x0, y0), (prompt + cmd[:shown])[:COLS + 2], font=f_term_b, fill=BLUE)
        emit(f, 1 / FPS)
    d.text((x0, y0), (prompt + cmd)[:COLS + 2], font=f_term_b, fill=BLUE)
    # Reveal the output line by line.
    lines = wrap(s["out"])
    y = y0 + LINE_H + 6
    for line in lines:
        d.text((x0, y), line, font=f_term, fill=color(line))
        y += LINE_H
        emit(img, 0.04)
    hold = 2.2 + 0.11 * len(lines)
    if s["actor"] in ("cubicle", "operator") and len(lines) > 6:
        hold += 3.5
    emit(img, min(hold, 11))

card([("What the security lead gets", f_sub, FG),
      (f"Contain: {t.get('isolation', 'gVisor')} sandbox, default-deny network, secrets the agent never sees.", f_small, FG),
      ("Record: every command, file change and connection, in a tamper-evident log.", f_small, FG),
      ("Prove: a receipt built from the machine's record, signed classical + post-quantum.", f_small, FG),
      ("Stop: one call cuts an agent's network and credentials in under a millisecond.", f_small, FG),
      ("Runs in your own cloud account. No vendor control plane.", f_small, MUTED)], 7)
ff.stdin.close()
ff.wait()
print(f"{OUT}: {frames / FPS:.0f} s, {frames} frames", file=sys.stderr)
