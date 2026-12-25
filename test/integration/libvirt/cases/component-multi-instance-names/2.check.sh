python3 - "$LOG_DIR/2.pre-apply-plan.json" <<'PY'
import json
import sys

with open(sys.argv[1], encoding="utf-8") as plan_file:
    plan = json.load(plan_file)
summary = plan["summary"]
remote = {name: summary[name] for name in ("create", "update", "delete", "operations")}
if any(remote.values()):
    raise SystemExit(f"moving mounts into for_each planned remote changes: {remote}")
moves = {move["from"]: move["to"] for move in plan["moves"]}
if len(moves) != 8:
    raise SystemExit(f"expected 8 moves, got {moves}")
for source, target in moves.items():
    tag = source.removeprefix("host.cihost.components.").split(".", 1)[0]
    want = source.replace(f".components.{tag}.", f'.components.transport["{tag}"].', 1)
    if target != want:
        raise SystemExit(f"unexpected move {source} -> {target}")
PY
assert_remote "moving the mounts into for_each did not touch files or restart services" \
  "{ systemctl show -p InvocationID --value dbf-transport-alpha.service dbf-transport-beta.service; stat -c '%d:%i:%Y' /etc/debianform-multi-alpha.conf /etc/debianform-multi-beta.conf /etc/systemd/system/dbf-transport-alpha.service /etc/systemd/system/dbf-transport-beta.service; } | diff - /var/lib/debianform-integration/multi-instance.identity"
assert_remote "state uses the for_each addresses" \
  "grep -F 'host.cihost.components.transport[\\\"alpha\\\"].services.service[\\\"dbf-transport-alpha\\\"]' /var/lib/debianform-integration/multi-instance-state.json && grep -F 'host.cihost.components.transport[\\\"beta\\\"].services.service[\\\"dbf-transport-beta\\\"]' /var/lib/debianform-integration/multi-instance-state.json && ! grep -Fq 'host.cihost.components.alpha.' /var/lib/debianform-integration/multi-instance-state.json && ! grep -Fq 'host.cihost.components.beta.' /var/lib/debianform-integration/multi-instance-state.json"
