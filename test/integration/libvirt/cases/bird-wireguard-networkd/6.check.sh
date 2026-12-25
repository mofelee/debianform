assert_remote_eventually "both WireGuard links use the initial MTU, endpoint, and address" \
  "test \"\$(cat /sys/class/net/wg-one/mtu /sys/class/net/wg-two/mtu | paste -s -d ' ')\" = '1420 1420' && wg show wg-one endpoints | grep -F '192.0.2.10:51820' && wg show wg-two endpoints | grep -F '192.0.2.10:51820' && ip -4 address show dev wg-one | grep -F '10.91.0.1/32' && ip -4 address show dev wg-two | grep -F '10.92.0.1/32'"
run_remote "record the identity of both links" \
  "install -d -m 0755 /var/lib/debianform-networkd-recreate && cat /sys/class/net/wg-one/ifindex /sys/class/net/wg-two/ifindex > /var/lib/debianform-networkd-recreate/initial.ifindex"
