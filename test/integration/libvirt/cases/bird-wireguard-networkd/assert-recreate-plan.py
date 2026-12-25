#!/usr/bin/env python3
"""Check that a plan recreates exactly the given links through one reload."""

import json
import sys

PREFIX = "host.cihost.systemd.networkd."

path, *links = sys.argv[1:]
with open(path, encoding="utf-8") as plan_file:
    operations = {item["address"]: item for item in json.load(plan_file)["operations"]}

want = {PREFIX + "restart", 'host.cihost.script["record_links"]'}
want |= {f'{PREFIX}recreate["{link}"]' for link in links}
if set(operations) != want:
    raise SystemExit(f"{path}: operations={sorted(operations)}, want={sorted(want)}")

command = operations[PREFIX + "restart"]["command_preview"]
targets = "for link in " + " ".join(f"'{link}'" for link in links) + "; do"
if targets not in command or command.count("networkctl reload") != 1:
    raise SystemExit(f"{path}: unexpected reload command: {command}")
if command.index("ip link delete") > command.index("networkctl reload"):
    raise SystemExit(f"{path}: links are not deleted before the reload")
