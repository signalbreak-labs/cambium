#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 signalbreak-labs
"""Fetch pinned Git objects or prepare private, normalized benchmark inputs."""

import argparse
import os
from pathlib import Path
import re
import subprocess
from tempfile import TemporaryDirectory

JUNOS_ROOT = "24.4/24.4R2/native/conf-and-rpcs"
JUNOS = ("juniper", "Juniper/yang", "7a619c35c7d59d87fc224d96bd215aaa4e02ed25",
         (f"{JUNOS_ROOT}/junos/conf/models", f"{JUNOS_ROOT}/common/models"))
OPENCONFIG = ("openconfig", "openconfig/public", "209d0b27b3a5f88a52e0bfd2f7e82dfc4d62099c",
              ("release/models", "third_party/ietf"))


def fetch(cache):
    """Publish the snapshot only after both sparse checkouts complete."""
    cache.parent.mkdir(parents=True, exist_ok=True)
    if cache.exists():
        raise ValueError(f"cache destination already exists: {cache}")
    with TemporaryDirectory(dir=cache.parent) as tmp:
        snapshot = Path(tmp) / "models"
        for name, remote, pin, paths in (JUNOS, OPENCONFIG):
            repo = snapshot / name
            subprocess.run(["git", "init", "-q", str(repo)], check=True)
            git = ["git", "-C", str(repo)]
            subprocess.run(git + ["remote", "add", "origin", f"https://github.com/{remote}.git"], check=True)
            subprocess.run(git + ["sparse-checkout", "set", *paths], check=True)
            subprocess.run(git + ["fetch", "--depth=1", "--filter=blob:none", "origin", pin], check=True)
            subprocess.run(git + ["checkout", "-q", "--detach", pin], check=True)
        snapshot.rename(cache)


def prepare(cache, dest, source):
    name, _, pin, paths = source
    repo = cache / name
    if not repo.is_dir():
        raise ValueError(f"missing models cache repository: {repo}")
    # Read the pinned Git objects, even when the checkout contains local edits.
    # Disallow lazy network fetches from incomplete partial clones.
    env = dict(os.environ, GIT_ALLOW_PROTOCOL="", GIT_NO_LAZY_FETCH="1", GIT_NO_REPLACE_OBJECTS="1")
    git = ["git", "-C", str(repo)]
    files = subprocess.check_output(git + ["ls-tree", "-rz", pin, "--", *paths], env=env)
    models = dest / name
    models.mkdir()
    modules = []
    for entry in files.split(b"\0"):
        if not entry:
            continue
        header, path = entry.decode().split("\t", 1)
        if not path.endswith(".yang"):
            continue
        mode, kind, oid = header.split(" ")
        if kind != "blob" or mode != "100644":
            raise ValueError(f"unexpected Git entry for {path}")
        data = subprocess.check_output(git + ["cat-file", "blob", oid], env=env)
        filename = Path(path).name
        if filename in ("junos-conf-class-of-service@2024-01-01.yang",
                        "junos-conf-dynamic-profiles@2024-01-01.yang"):
            before, after = br'pattern "\*";', br'pattern "\\*";'
            if data.count(before) != 5:
                raise ValueError(f"expected five wildcard escapes in {filename}")
            data = data.replace(before, after)
        # All filenames in these two pinned trees are unique within their set.
        with (models / filename).open("xb") as out:
            out.write(data)
        if path.startswith(paths[0] + "/"):
            if name == "juniper":
                modules.append(filename.split("@")[0])
            elif re.search(rb"(?m)^module\s+", data):
                modules.append(Path(filename).stem)
    modules.sort()
    if name == "openconfig":
        # Implement identity definitions before defaults in modules that use them.
        first = ["iana-if-type", *(m for m in modules if m.endswith("-types")), "openconfig-policy-forwarding"]
        modules = first + [m for m in modules if m not in first]
    expected = 32 if name == "juniper" else 178  # includes iana-if-type
    if len(modules) != expected:
        raise ValueError(f"expected {expected} modules from {name}, found {len(modules)}")
    (models / "modules.txt").write_text("\n".join(modules) + "\n")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=["fetch", "prepare"])
    parser.add_argument("dest", type=Path)
    args = parser.parse_args()
    if args.action == "fetch":
        fetch(args.dest)
        return
    with TemporaryDirectory() as tmp:
        cache = os.environ.get("CAMBIUM_BENCH_MODELS")
        if cache is None:
            cache = Path(tmp) / "models"
            fetch(cache)
        for source in (JUNOS, OPENCONFIG):
            prepare(Path(cache), args.dest, source)


if __name__ == "__main__":
    main()
