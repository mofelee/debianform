assert_remote "removing the declarations removed the files and links" \
  "test ! -e /etc/systemd/network/10-wg-one.netdev && test ! -e /etc/systemd/network/10-wg-two.netdev && ! ip link show wg-one && ! ip link show wg-two"
run_remote "remove networkd recreate artifacts" \
  "rm -rf /var/lib/debianform-networkd-recreate /var/lib/debianform-integration /var/lock/debianform-integration"
assert_remote "networkd recreate artifacts are gone" \
  "test ! -e /var/lib/debianform-networkd-recreate && test ! -e /etc/debianform-networkd-recreate && test ! -e /var/lib/debianform-integration"
