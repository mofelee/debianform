python3 "$CASE_DIR/assert-recreate-plan.py" "$LOG_DIR/8.pre-apply-plan.json" wg-one wg-two
assert_remote "both links were recreated" \
  "! grep -Fx \"\$(cat /sys/class/net/wg-one/ifindex)\" /var/lib/debianform-networkd-recreate/initial.ifindex && ! grep -Fx \"\$(cat /sys/class/net/wg-two/ifindex)\" /var/lib/debianform-networkd-recreate/initial.ifindex"
assert_remote_eventually "both running links use the new MTU and endpoint and kept their address" \
  "test \"\$(cat /sys/class/net/wg-one/mtu /sys/class/net/wg-two/mtu | paste -s -d ' ')\" = '1380 1380' && wg show wg-one endpoints | grep -F '192.0.2.20:51821' && wg show wg-two endpoints | grep -F '192.0.2.20:51821' && ip -4 address show dev wg-one | grep -F '10.91.0.1/32' && ip -4 address show dev wg-two | grep -F '10.92.0.1/32'"
assert_remote "the post-reload script ran once after both links returned" \
  "test \"\$(cat /var/lib/debianform-networkd-recreate/post-reload.log)\" = '1380 1380'"
run_remote "record the identity of the second link" \
  "cat /sys/class/net/wg-two/ifindex > /var/lib/debianform-networkd-recreate/two.ifindex"
