# The same two files as step 3 under new addresses: the policy file moves to
# another component and the WAN file moves to the native networkd provider.
component "renamed_policy" {
  files {
    file "/etc/systemd/network/30-dbf-policy.network" {
      content = <<-EOT
        [Match]
        Name=dbf-policy0

        [Network]
        Address=198.51.100.2/32

        [Route]
        Destination=203.0.113.0/24
        Scope=link
        Table=100

        [RoutingPolicyRule]
        From=198.51.100.2/32
        Table=100
      EOT
      on_change = script.reload_networkd
    }
  }
}

host "cihost" {
  ssh {
    host          = "__DBF_VM_IP__"
    user          = "root"
    identity_file = "${path.module}/id_ed25519"
  }
  state {
    path      = "/var/lib/debianform-integration/shared-script-networkd-state.json"
    lock_path = "/var/lock/debianform-integration/shared-script-networkd-state.lock"
  }
  platform {
    architecture = "amd64"
    codename     = "__DBF_TARGET_CODENAME__"
  }
  components = [component.renamed_policy]

  systemd {
    networkd {
      network "20-dbf-wan" {
        content = <<-EOT
          [Match]
          Name=dbf-wan0

          [Network]
          Address=192.0.2.2/32
        EOT
      }
    }
  }
}
