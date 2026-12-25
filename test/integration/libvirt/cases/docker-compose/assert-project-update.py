#!/usr/bin/env python3
"""Require one changed Compose file and the project update that it causes."""

import json
import sys

path, changed_file = sys.argv[1:]
with open(path, encoding="utf-8") as handle:
    plan = json.load(handle)
prefix = 'host.cihost.docker.compose["app"].'
actual = {change["address"]: change["action"] for change in plan["changes"]}
expected = {prefix + changed_file: "update", prefix + "project": "update"}
if actual != expected:
    raise SystemExit(f"unexpected changes: {actual}, want {expected}")
