python3 "$CASE_DIR/assert-recreate-plan.py" "$LOG_DIR/9.drift-plan.json" wg-one
grep -F 'resume networkd activation of wg-one' "$LOG_DIR/9.drift-plan.json"
assert_remote "the retry recreated the first link although its file already matched" \
  "! grep -Fx \"\$(cat /sys/class/net/wg-one/ifindex)\" /var/lib/debianform-networkd-recreate/one.ifindex"
assert_remote "the unchanged second link was not recreated" \
  "cat /sys/class/net/wg-two/ifindex | diff /var/lib/debianform-networkd-recreate/two.ifindex -"
assert_remote_eventually "the first link uses the new MTU and the same endpoint and address" \
  "test \"\$(cat /sys/class/net/wg-one/mtu)\" = 1300 && wg show wg-one endpoints | grep -F '192.0.2.20:51821' && ip -4 address show dev wg-one | grep -F '10.91.0.1/32'"
assert_remote "the retry ran the pending post-reload script once" \
  "test \"\$(paste -s -d ',' /var/lib/debianform-networkd-recreate/post-reload.log)\" = '1380 1380,1300 1380'"
