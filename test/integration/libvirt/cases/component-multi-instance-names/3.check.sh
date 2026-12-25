assert_remote "removing one for_each key destroyed only that instance" \
  "! systemctl is-active --quiet dbf-transport-alpha.service && test ! -e /etc/systemd/system/dbf-transport-alpha.service && test ! -e /etc/debianform-multi-alpha.conf && test ! -e /var/lib/debianform-multi/alpha"
assert_remote "the remaining instance was not restarted or rewritten" \
  "systemctl is-active --quiet dbf-transport-beta.service && grep -Fx \"\$(systemctl show -p InvocationID --value dbf-transport-beta.service)\" /var/lib/debianform-integration/multi-instance.identity && grep -Fx \"\$(stat -c '%d:%i:%Y' /etc/debianform-multi-beta.conf)\" /var/lib/debianform-integration/multi-instance.identity"
assert_remote "state keeps only the remaining instance" \
  "! grep -Fq 'transport[\\\"alpha\\\"]' /var/lib/debianform-integration/multi-instance-state.json && grep -Fq 'transport[\\\"beta\\\"]' /var/lib/debianform-integration/multi-instance-state.json"
