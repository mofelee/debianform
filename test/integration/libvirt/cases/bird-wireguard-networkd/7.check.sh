python3 "$SCRIPT_DIR/assert-noop-plan.py" "$LOG_DIR/7.pre-apply-plan.json"
assert_remote "declaring recreate kept both links" \
  "cat /sys/class/net/wg-one/ifindex /sys/class/net/wg-two/ifindex | diff /var/lib/debianform-networkd-recreate/initial.ifindex -"
assert_remote "declaring recreate ran no post-reload script" \
  "test ! -e /var/lib/debianform-networkd-recreate/post-reload.log"
