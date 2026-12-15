# cubicle-files-v1 inside the guest: the second implementation of the digest in digest.go.
# Run as: python3 -I -B -S -c <this> <workdir>. Standard library only; no project imports.
# Prints exactly one line, "cubicle-files-v1 <hex>", or exits 3 with the reason on stderr.
import hashlib
import os
import stat
import sys

MAX_FILES = 100000


def fail(msg):
    sys.stderr.write(msg + "\n")
    sys.exit(3)


def show(p):
    return p.decode("utf-8", "backslashreplace")


def main():
    if len(sys.argv) != 2 or not sys.argv[1].startswith("/"):
        fail("usage: guest.py /absolute/workdir")
    os.chdir(sys.argv[1])
    entries = []
    stack = [b""]
    while stack:
        rel = stack.pop()
        with os.scandir(rel or b".") as it:
            for e in it:
                p = rel + b"/" + e.name if rel else e.name
                try:
                    p.decode("utf-8")
                except UnicodeDecodeError:
                    fail("unsupported: %s: path is not valid UTF-8" % show(p))
                st = os.lstat(p)
                if stat.S_ISDIR(st.st_mode):
                    stack.append(p)
                    continue
                if not stat.S_ISREG(st.st_mode):
                    fail("unsupported: %s: not a regular file or directory" % show(p))
                if len(entries) == MAX_FILES:
                    fail("unsupported: more than %d files" % MAX_FILES)
                fd = os.open(p, os.O_RDONLY | os.O_NOFOLLOW)
                h, n = hashlib.sha256(), 0
                with os.fdopen(fd, "rb") as f:
                    while True:
                        b = f.read(1 << 20)
                        if not b:
                            break
                        h.update(b)
                        n += len(b)
                entries.append((p, n, h.digest()))
    entries.sort(key=lambda t: t[0])
    d = hashlib.sha256(b"cubicle-files-v1\x00")
    for p, n, s in entries:
        d.update(len(p).to_bytes(4, "big") + p + n.to_bytes(8, "big") + s)
    sys.stdout.write("cubicle-files-v1 " + d.hexdigest() + "\n")


main()
