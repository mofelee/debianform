python3 "$CASE_DIR/assert-transfer-plan.py" "$LOG_DIR/4.pre-apply-plan.json"
assert_remote "address changes kept both files in place" \
  "stat -c '%n %d:%i' /etc/systemd/network/20-dbf-wan.network /etc/systemd/network/30-dbf-policy.network | diff - /var/lib/debianform-shared-script-networkd/files.identity"
assert_remote "address changes kept both runtime interfaces" \
  "cat /sys/class/net/dbf-wan0/ifindex /sys/class/net/dbf-policy0/ifindex | diff - /var/lib/debianform-shared-script-networkd/links.identity"
assert_remote "address changes did not execute the host script" \
  "test \"\$(cat /var/lib/debianform-shared-script-networkd/reload.count)\" = 2"
assert_remote "both interfaces kept their addresses" \
  "ip -4 address show dev dbf-wan0 | grep -F '192.0.2.2/32' && ip -4 address show dev dbf-policy0 | grep -F '198.51.100.2/32'"
assert_remote "state holds only the new addresses with managed ownership" \
  "python3 -c 'import json; r = json.load(open(\"/var/lib/debianform-integration/shared-script-networkd-state.json\"))[\"resources\"]; assert len(r) == 2 and all(v[\"ownership\"] == \"managed\" for v in r.values()) and not any(\"wan_network\" in a or \"policy_route\" in a for a in r), r'"
