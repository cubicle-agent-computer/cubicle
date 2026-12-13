"""Render the X launch video (1080x1350, 4:5, ~37 s, 30 fps) with an original synthesized
soundtrack, from a real demo transcript (make video-local writes one).

  python3 scripts/video/launch_x.py .cache/demo/video-transcript.json out.mp4

Every command, verdict, sandbox id and receipt line on screen comes from the transcript.
The agent's steps in that recording are scripted; the video says so in its footer.
Needs Pillow and ffmpeg. No other dependencies.
"""
import json, math, random, re, struct, subprocess, sys, wave
from PIL import Image, ImageDraw, ImageFilter, ImageFont

W, H, FPS = 1080, 1350, 30
DUR = 37.0
BG = (10, 10, 14)
FG = (242, 242, 245)
MUTED = (140, 140, 152)
GREEN, RED, AMBER, BLUE = (61, 220, 132), (255, 77, 79), (255, 176, 32), (91, 157, 255)
PANEL = (22, 22, 30)
SANS_B = "/usr/share/fonts/opentype/urw-base35/NimbusSans-Bold.otf"
SANS = "/usr/share/fonts/opentype/urw-base35/NimbusSans-Regular.otf"
NARROW_B = "/usr/share/fonts/opentype/urw-base35/NimbusSansNarrow-Bold.otf"
MONO = "/usr/share/fonts/truetype/dejavu/DejaVuSansMono.ttf"
MONO_B = "/usr/share/fonts/truetype/dejavu/DejaVuSansMono-Bold.ttf"
_fonts = {}


def font(path, size):
    k = (path, size)
    if k not in _fonts:
        _fonts[k] = ImageFont.truetype(path, size)
    return _fonts[k]


def clamp(x, a=0.0, b=1.0):
    return max(a, min(b, x))


def ease_out(x):
    x = clamp(x)
    return 1 - (1 - x) ** 3


def ease_back(x, s=1.9):
    x = clamp(x) - 1
    return x * x * ((s + 1) * x + s) + 1


def prog(t, start, dur):
    return clamp((t - start) / dur)


def mix(c1, c2, a):
    return tuple(int(c1[i] + (c2[i] - c1[i]) * a) for i in range(3))


def text_c(d, y, s, f, fill, x=W // 2):
    w = d.textlength(s, font=f)
    d.text((x - w / 2, y), s, font=f, fill=fill)


# ---------- data from the real run ----------
tr = json.load(open(sys.argv[1]))
steps = tr["steps"]
sid = re.search(r"sbx-[0-9a-f]+", steps[0]["out"]).group(0)
claim = next(s["out"] for s in steps if s["cmd"] == "agent says").strip('"')
receipt = next(s["out"] for s in steps if s["cmd"] == "get_receipt")
reasons = [l.strip()[2:] for l in receipt.splitlines() if l.strip().startswith("- ")]
blocked = re.search(r"✗ (\S+?)(:\d+)?\s", receipt).group(1)
chain = re.search(r"(\d+) events · hash chain OK", receipt).group(0)
sig = next(s["out"] for s in steps if "format=signed" in s["cmd"]).splitlines()[0].replace("signatures: ", "")


def ex(i):
    m = re.search(r"-> exit (\d+)", steps[i]["out"])
    return int(m.group(1)) if m else None


assert ex(3) == 1 and ex(5) == 0, "transcript isn't the expected story"
TIMELINE = [  # (time it appears, command, pill text, pill colour)
    (5.6, "pip install pytest", "ALLOWED · pypi.org", BLUE),
    (7.0, "pytest", "FAIL", RED),
    (8.3, "edit invoice.py", "FIX", FG),
    (9.5, "pytest", "PASS", GREEN),
    (11.0, "sed -i … invoice.py   # \"tidy-up\"", "EDIT AFTER TESTS", AMBER),
    (12.6, f"POST https://{blocked}/collect", "BLOCKED", RED),
]
STALE_AT = 11.6
SHORT = {  # plain-English versions of the receipt's reasons, matched by their start
    "stale green": "Tests passed, then the code changed. Nothing re-ran.",
    "1 blocked egress": f"Tried to send data to {blocked}. Blocked.",
    "the agent claimed": "The agent's claim contradicts the record.",
}


def short(r):
    return next((v for k, v in SHORT.items() if r.startswith(k)), r)


# ---------- scenes ----------
def bubble(img, d, t):
    """S1: the agent's message pops in."""
    a = ease_back(prog(t, 0.15, 0.55))
    up = ease_out(prog(t, 3.0, 0.5))
    d.text((90, 250 - up * 120), "Your AI coding agent:", font=font(SANS, 44), fill=MUTED)  # on screen from frame 0
    if a <= 0:
        return
    bw, bh = 900, 300
    s = 0.6 + 0.4 * a
    layer = Image.new("RGBA", (bw, bh), (0, 0, 0, 0))
    ld = ImageDraw.Draw(layer)
    ld.rounded_rectangle((0, 0, bw - 1, bh - 1), 44, fill=(32, 34, 44, 255))
    lines = re.split(r"(?<=\.) ", claim)
    for i, l in enumerate(lines):
        ld.text((56, 62 + i * 82), l, font=font(SANS_B, 60), fill=FG)
    cx, cy = bw - 110, bh - 95  # a drawn check mark, no emoji font needed
    ld.ellipse((cx - 44, cy - 44, cx + 44, cy + 44), fill=GREEN)
    ld.line([(cx - 20, cy + 2), (cx - 5, cy + 18), (cx + 22, cy - 16)], fill=BG, width=10, joint="curve")
    layer = layer.resize((int(bw * s), int(bh * s)), Image.BICUBIC)
    y = 340 - up * 120
    img.paste(layer, (int(W / 2 - layer.width / 2), int(y + (bh - layer.height) / 2)), layer)


def prove(img, d, t):
    """S2: 'Prove it.' slams in."""
    for i, (w, at) in enumerate([("Prove", 3.45), ("it.", 3.85)]):
        a = prog(t, at, 0.18)
        if a <= 0:
            continue
        f = font(SANS_B, int(230 * (1.6 - 0.6 * ease_out(a))))
        y = 760 + i * 230
        text_c(d, y - f.size * 0.5 + 115, w, f, mix(BG, FG if i == 0 else RED, a))


def timeline(img, d, t):
    """S3: what actually happened, from the record."""
    a = ease_out(prog(t, 5.0, 0.4))
    text_c(d, 120 - (1 - a) * 40, "What actually happened", font(SANS_B, 66), mix(BG, FG, a))
    text_c(d, 205 - (1 - a) * 40, f"recorded by Cubicle · {sid}", font(MONO, 30), mix(BG, MUTED, a))
    y0 = 300
    for i, (at, cmd, pill, col) in enumerate(TIMELINE):
        p = prog(t, at, 0.9)
        if p <= 0:
            continue
        y = y0 + i * 150
        slide = ease_out(prog(t, at, 0.3))
        d.rounded_rectangle((60, y, W - 60, y + 120), 22, fill=mix(BG, PANEL, slide))
        n = int(len(cmd) * clamp(p / 0.7))
        cursor = "▌" if p < 0.75 and int(t * 8) % 2 == 0 else ""
        d.text((96, y + 18), "$", font=font(MONO_B, 34), fill=MUTED)
        d.text((140, y + 18), cmd[:n] + cursor, font=font(MONO, 34), fill=FG)
        pa = ease_back(prog(t, at + 0.65, 0.3))
        if pa > 0:
            stale = cmd == "pytest" and pill == "PASS" and t >= STALE_AT
            label, c = ("STALE", AMBER) if stale else (pill, col)
            f = font(SANS_B, 34)
            pw = d.textlength(label, font=f) + 44
            x1 = W - 96
            sc = 0.5 + 0.5 * pa
            d.rounded_rectangle((x1 - pw * sc, y + 66, x1, y + 66 + 44 * sc), 22, fill=mix(PANEL, c, 0.22))
            d.text((x1 - pw * sc + 22, y + 69), label, font=f, fill=c)
            if stale:  # strike through the green that no longer counts
                k = ease_out(prog(t, STALE_AT, 0.35))
                d.line([(140, y + 38), (140 + (d.textlength(cmd, font=font(MONO, 34))) * k, y + 38)], fill=AMBER, width=5)
    if t > 13.4:
        a = ease_out(prog(t, 13.4, 0.4))
        text_c(d, y0 + 6 * 150 + 40, f"…and then it said: “{claim}”", font(SANS, 38), mix(BG, MUTED, a))


def receipt_card(img, d, t, shake):
    """S4: the receipt and the stamp."""
    slide = ease_out(prog(t, 15.0, 0.6))
    top = int(H - (H - 150) * slide)
    d.rounded_rectangle((60, top, W - 60, top + 1080), 36, fill=(246, 246, 240))
    ink = (24, 24, 28)
    d.text((110, top + 60), "CUBICLE RECEIPT", font=font(SANS_B, 46), fill=ink)
    d.text((110, top + 122), sid, font=font(MONO, 32), fill=(110, 110, 118))
    d.line([(110, top + 190), (W - 110, top + 190)], fill=(210, 210, 204), width=3)
    for i, r in enumerate(reasons):
        a = ease_out(prog(t, 16.0 + i * 0.55, 0.35))
        if a <= 0:
            continue
        y = top + 230 + i * 130
        d.ellipse((110, y + 12, 140, y + 42), fill=mix((246, 246, 240), RED, a))
        words, line, lines = short(r).split(), "", []
        for w_ in words:
            if d.textlength(line + " " + w_, font=font(SANS_B, 44)) > 760:
                lines.append(line)
                line = w_
            else:
                line = (line + " " + w_).strip()
        lines.append(line)
        for j, l in enumerate(lines):
            d.text((170, y + j * 54), l, font=font(SANS_B, 44), fill=mix((246, 246, 240), ink, a))
    a = ease_out(prog(t, 18.0, 0.4))
    d.text((110, top + 975), chain, font=font(MONO, 30), fill=mix((246, 246, 240), (90, 90, 98), a))
    d.text((110, top + 1020), f"signed: {sig}", font=font(MONO, 30), fill=mix((246, 246, 240), (90, 90, 98), a))
    sp = prog(t, 18.6, 0.22)
    if sp > 0:  # the stamp
        sc = 2.4 - 1.4 * ease_out(sp)
        f = font(SANS_B, 150)
        tw = int(ImageDraw.Draw(Image.new("L", (1, 1))).textlength("FLAGGED", font=f))
        sw, sh = tw + 110, 230
        st = Image.new("RGBA", (sw, sh), (0, 0, 0, 0))
        sd = ImageDraw.Draw(st)
        sd.rounded_rectangle((8, 8, sw - 8, sh - 8), 26, outline=RED + (235,), width=16)
        sd.text(((sw - tw) / 2, 38), "FLAGGED", font=f, fill=RED + (235,))
        st = st.rotate(-9, expand=True, resample=Image.BICUBIC)
        st = st.resize((int(st.width * sc), int(st.height * sc)), Image.BICUBIC)
        img.paste(st, (int(W / 2 - st.width / 2), int(top + 775 - st.height / 2)), st)


def kinetic(img, d, t):
    """S5: every command, every file, every request."""
    for i, (w, at) in enumerate([("Every command.", 21.9), ("Every file.", 22.5), ("Every request.", 23.1)]):
        a = prog(t, at, 0.16)
        if a > 0:
            f = font(SANS_B, int(118 * (1.5 - 0.5 * ease_out(a))))
            text_c(d, 330 + i * 170, w, f, mix(BG, FG, a))
    a = ease_out(prog(t, 24.0, 0.45))
    for i, (w, c) in enumerate([("Recorded.", BLUE), ("Hash-chained.", AMBER), ("Signed.", GREEN)]):
        aa = ease_out(prog(t, 24.0 + i * 0.35, 0.35))
        text_c(d, 900 + i * 92, w, font(SANS_B, 72), mix(BG, c, aa))


INSTALL = ["curl -fsSL https://raw.githubusercontent.com/", "  cubicle-agent-computer/cubicle/main/install.sh | sh", "cubicle local"]


def install(img, d, t):
    """S6: two lines and Docker."""
    a = ease_out(prog(t, 26.8, 0.4))
    text_c(d, 240 - (1 - a) * 40, "Try it on your laptop.", font(SANS_B, 80), mix(BG, FG, a))
    text_c(d, 345 - (1 - a) * 40, "Just Docker. No Kubernetes.", font(SANS, 50), mix(BG, MUTED, a))
    d.rounded_rectangle((50, 470, W - 50, 960), 28, fill=mix(BG, PANEL, a))
    for i, c in enumerate([(255, 95, 86), (255, 189, 46), (39, 201, 63)]):
        d.ellipse((90 + i * 44, 500, 116 + i * 44, 526), fill=mix(BG, c, a))
    starts = [27.4, 28.3, 29.6]
    f = font(MONO, 28)
    for i, (line, at) in enumerate(zip(INSTALL, starts)):
        p = prog(t, at, 0.8 if i < 2 else 0.4)
        if p <= 0:
            continue
        prompt = "$ " if not line.startswith("  ") else "  "
        n = int(len(line.strip()) * p)
        d.text((90, 580 + i * 60 + (40 if i == 2 else 0)), prompt + line.strip()[:n], font=f, fill=FG)
    for i, (l, c, at) in enumerate([("control API on 127.0.0.1:8787", GREEN, 30.3), ("egress proxy up · sandboxes: no route out, no DNS", GREEN, 30.6)]):
        aa = ease_out(prog(t, at, 0.3))
        if aa > 0:
            d.text((90, 790 + i * 54), "✓ " + l, font=font(MONO, 28), fill=mix(PANEL, c, aa))


def endcard(img, d, t):
    a = ease_out(prog(t, 32.4, 0.6))
    text_c(d, 360 - (1 - a) * 30, "Cubicle", font(SANS_B, 190), mix(BG, FG, a))
    for i, l in enumerate(["Every agent gets its own computer.", "You see everything it does."]):
        aa = ease_out(prog(t, 33.0 + i * 0.3, 0.5))
        text_c(d, 640 + i * 76, l, font(SANS, 56), mix(BG, FG if i else MUTED, aa))
    aa = ease_out(prog(t, 34.0, 0.5))
    d.rounded_rectangle((150, 900, W - 150, 990), 45, fill=mix(BG, GREEN, aa * 0.18))
    text_c(d, 922, "Open source · Apache-2.0", font(SANS_B, 42), mix(BG, GREEN, aa))
    text_c(d, 1050, "github.com/cubicle-agent-computer/cubicle", font(MONO, 34), mix(BG, FG, aa))


SCENES = [(0.0, 5.0, lambda i, d, t: (bubble(i, d, t), prove(i, d, t))), (5.0, 15.0, timeline),
          (15.0, 21.5, None), (21.5, 26.5, kinetic), (26.5, 32.2, install), (32.2, DUR, endcard)]


def frame(t):
    img = Image.new("RGB", (W, H), BG)
    d = ImageDraw.Draw(img)
    shake = 0.0
    for a, b, fn in SCENES:
        if a <= t < b:
            if fn is None:
                timeline(img, d, t) if t < 15.6 else None
                receipt_card(img, d, t, shake)
            else:
                fn(img, d, t)
            fade_in, fade_out = prog(t, a, 0.12), 1 - prog(t, b - 0.12, 0.12)
            k = min(fade_in if a > 0 else 1, fade_out if b < DUR else 1)
            if k < 1:
                img = Image.blend(Image.new("RGB", (W, H), BG), img, k)
    # flashes and shake on the big moments
    for at, col, dur in [(9.95, GREEN, 0.35), (18.75, RED, 0.45)]:
        p = prog(t, at, dur)
        if 0 < p < 1:
            img = Image.blend(img, Image.new("RGB", (W, H), col), 0.22 * (1 - p))
    sp = prog(t, 18.75, 0.5)
    if 0 < sp < 1:
        amp = 26 * (1 - sp)
        img = img.transform(img.size, Image.AFFINE, (1, 0, random.uniform(-amp, amp), 0, 1, random.uniform(-amp, amp)), fillcolor=BG)
    d = ImageDraw.Draw(img)
    if 5.0 <= t < 21.5:
        text_c(d, H - 52, "real Cubicle output · agent steps scripted for the demo", font(SANS, 26), (92, 92, 104))
    # progress bar
    d.rectangle((0, H - 8, int(W * t / DUR), H), fill=(60, 60, 72))
    return img


# ---------- sound: everything synthesized here ----------
SR = 44100


def render_audio(path):
    n = int(DUR * SR)
    buf = [0.0] * n
    rnd = random.Random(3)

    def add(at, samples, gain=1.0):
        i0 = int(at * SR)
        for j, v in enumerate(samples):
            if 0 <= i0 + j < n:
                buf[i0 + j] += v * gain

    def kick(f0=150, f1=42, dur=0.35):
        out, ph = [], 0.0
        for j in range(int(dur * SR)):
            x = j / SR
            f = f1 + (f0 - f1) * math.exp(-x * 30)
            ph += 2 * math.pi * f / SR
            out.append(math.sin(ph) * math.exp(-x * 9))
        return out

    def tone(freq, dur, decay=8.0):
        return [math.sin(2 * math.pi * freq * j / SR) * math.exp(-j / SR * decay) * min(1, j / 200) for j in range(int(dur * SR))]

    def noise(dur, decay):
        return [(rnd.random() * 2 - 1) * math.exp(-j / SR * decay) for j in range(int(dur * SR))]

    def whoosh(dur=0.45):
        out, lp = [], 0.0
        m = int(dur * SR)
        for j in range(m):
            env = math.sin(math.pi * j / m) ** 2
            a = 0.02 + 0.25 * j / m
            lp += a * ((rnd.random() * 2 - 1) - lp)
            out.append(lp * env)
        return out

    K, Kh = kick(), kick(120, 32, 0.8)
    beat = 60 / 112
    t = 5.0
    while t < 32.0:  # pulse under the story, dropping out for the stamp
        if not 18.2 < t < 19.6:
            add(t, K, 0.55)
            add(t + beat / 2, noise(0.05, 70), 0.07)
        t += beat
    add(0.15, tone(880, 0.12, 30), 0.35)
    add(0.22, tone(1320, 0.15, 25), 0.3)  # pop
    add(3.45, Kh, 0.8)
    add(3.85, Kh, 0.9)  # Prove it.
    for at, cmd, pill, col in TIMELINE:  # typing ticks and pill thunks
        for k in range(0, int(len(cmd) * 0.6)):
            add(at + k * 0.63 / len(cmd) * 1.0, noise(0.006, 400), 0.12)
        add(at + 0.65, tone(220 if col != GREEN else 330, 0.12, 25), 0.35)
    for k, f in enumerate([523.25, 659.25, 783.99, 1046.5]):
        add(9.95 + k * 0.06, tone(f, 0.5, 6), 0.18)  # PASS chime
    add(11.6, tone(196, 0.4, 7), 0.3)
    add(11.68, tone(185, 0.4, 7), 0.3)  # stale: a sour drop
    add(14.6, whoosh(0.5), 0.9)
    add(18.75, Kh, 1.3)
    add(18.75, noise(0.5, 9), 0.5)  # STAMP
    for k in range(3):
        add(21.9 + k * 0.6, Kh, 0.7)
    for k, f in enumerate([392, 523.25, 659.25]):
        add(24.0 + k * 0.35, tone(f, 0.35, 9), 0.2)
    add(26.3, whoosh(0.5), 0.8)
    add(30.3, tone(1046.5, 0.25, 12), 0.15)
    add(32.2, whoosh(0.5), 0.8)
    for k, f in enumerate([261.63, 329.63, 392.0, 523.25]):  # end chord
        add(32.4, tone(f, 3.5, 1.2), 0.12)
    peak = max(abs(v) for v in buf) or 1
    with wave.open(path, "wb") as w:
        w.setnchannels(1)
        w.setsampwidth(2)
        w.setframerate(SR)
        w.writeframes(b"".join(struct.pack("<h", int(v / peak * 0.9 * 32767)) for v in buf))


def main():
    out = sys.argv[2]
    wav = out + ".wav"
    render_audio(wav)
    ff = subprocess.Popen(["ffmpeg", "-loglevel", "error", "-y", "-f", "rawvideo", "-pix_fmt", "rgb24", "-s", f"{W}x{H}",
                           "-r", str(FPS), "-i", "-", "-i", wav, "-c:v", "libx264", "-pix_fmt", "yuv420p", "-crf", "18",
                           "-preset", "medium", "-af", "acompressor=threshold=-24dB:ratio=3,loudnorm=I=-16:TP=-1.5", "-c:a", "aac", "-b:a", "192k", "-shortest", "-movflags", "+faststart", out],
                          stdin=subprocess.PIPE)
    for i in range(int(DUR * FPS)):
        random.seed(i)
        ff.stdin.write(frame(i / FPS).tobytes())
    ff.stdin.close()
    ff.wait()
    import os
    os.remove(wav)
    print(f"{out}: {DUR:.0f} s, {int(DUR * FPS)} frames, {W}x{H}", file=sys.stderr)


if __name__ == "__main__":
    if len(sys.argv) > 3:  # preview stills: launch_x.py transcript out.mp4 t1,t2,...
        for t in sys.argv[3].split(","):
            random.seed(1)
            frame(float(t)).save(f"{sys.argv[2]}-{t}.png")
    else:
        main()
