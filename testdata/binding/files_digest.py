#!/usr/bin/env python3
"""Independent cubicle-files-v1 digest of a directory (stdlib only).

    python3 files_digest.py DIR

Every regular file under DIR is included; directories, modes and times are not.
Used to compute the expected digests in this folder without the Go code.
"""
import hashlib
import os
import sys


def files_sha256(files):
    digest = hashlib.sha256(b"cubicle-files-v1\0")
    for path, blob in sorted(files.items()):  # bytes keys: unsigned byte order
        digest.update(len(path).to_bytes(4, "big"))
        digest.update(path)
        digest.update(len(blob).to_bytes(8, "big"))
        digest.update(hashlib.sha256(blob).digest())
    return digest.hexdigest()


def read_dir(root):
    files = {}
    for dirpath, _, names in os.walk(root):
        for n in names:
            full = os.path.join(dirpath, n)
            rel = os.path.relpath(full, root).replace(os.sep, "/")
            with open(full, "rb") as f:
                files[os.fsencode(rel)] = f.read()
    return files


if __name__ == "__main__":
    print(files_sha256(read_dir(sys.argv[1])))
