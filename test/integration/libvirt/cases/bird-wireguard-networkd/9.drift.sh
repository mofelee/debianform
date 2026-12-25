run_remote "claim the name of the first link so that networkd cannot recreate it" \
  "printf '[NetDev]\nName=wg-one\nKind=vlan\n\n[VLAN]\nId=5\n' > /etc/systemd/network/05-blocker.netdev"
if dbf apply "${source_args[@]}" --auto-approve >"$LOG_DIR/9.timeout-apply.log" 2>&1; then
  cat "$LOG_DIR/9.timeout-apply.log"
  fail "apply succeeded although networkd did not recreate wg-one"
fi
cat "$LOG_DIR/9.timeout-apply.log"
grep -F 'networkd did not recreate link wg-one within 30s' "$LOG_DIR/9.timeout-apply.log"
assert_remote "the timed-out apply wrote the file and did not run the post-reload script" \
  "grep -Fx 'MTUBytes=1300' /etc/systemd/network/10-wg-one.netdev && test \"\$(wc -l < /var/lib/debianform-networkd-recreate/post-reload.log)\" = 1"
# networkd keeps the blocking netdev in memory on some releases until it restarts.
run_remote "remove the blocker and restart networkd" \
  "rm /etc/systemd/network/05-blocker.netdev && systemctl restart systemd-networkd.service"
assert_remote_eventually "networkd created the first link again without DebianForm" \
  "test -e /sys/class/net/wg-one/ifindex"
run_remote "record the identity of the first link" \
  "cat /sys/class/net/wg-one/ifindex > /var/lib/debianform-networkd-recreate/one.ifindex"
