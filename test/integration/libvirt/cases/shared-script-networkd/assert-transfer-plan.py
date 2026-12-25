#!/usr/bin/env python3

import json
import sys

EXPECTED = {
    'host.cihost.components.policy_route.files.file["/etc/systemd/network/30-dbf-policy.network"]': "forget",
    'host.cihost.components.wan_network.files.file["/etc/systemd/network/20-dbf-wan.network"]': "forget",
    'host.cihost.components.renamed_policy.files.file["/etc/systemd/network/30-dbf-policy.network"]': "adopt",
    'host.cihost.systemd.networkd.network["20-dbf-wan"]': "adopt",
}

with open(sys.argv[1], encoding="utf-8") as plan_file:
    plan = json.load(plan_file)

actions = {change["address"]: change["action"] for change in plan["changes"]}
if actions != EXPECTED or plan["summary"]["operations"] != 0:
    raise SystemExit(f"expected a state-only transfer, got {actions} and {plan['summary']}")
