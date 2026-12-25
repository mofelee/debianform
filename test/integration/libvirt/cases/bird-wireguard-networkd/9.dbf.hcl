# One tunnel changes. 9.drift.sh first makes its recreation time out.
host "cihost" {
  ssh {
    host          = "__DBF_VM_IP__"
    user          = "root"
    identity_file = "${path.module}/id_ed25519"
  }

  state {
    path      = "/var/lib/debianform-integration/networkd-recreate-state.json"
    lock_path = "/var/lock/debianform-integration/networkd-recreate-state.lock"
  }

  platform {
    architecture = "amd64"
    codename     = "__DBF_TARGET_CODENAME__"
  }

  packages {
    package "wireguard-tools" {}
  }

  directories {
    directory "/etc/debianform-networkd-recreate" {
      owner = "root"
      group = "systemd-network"
      mode  = "0750"
    }
  }

  secrets {
    file "/etc/debianform-networkd-recreate/wg.key" {
      source = "secrets/wg-core.key"
      owner  = "root"
      group  = "systemd-network"
      mode   = "0640"
    }
  }

  systemd {
    networkd {
      network "20-wg-one" {
        content = <<-EOT
          [Match]
          Name=wg-one

          [Network]
          Address=10.91.0.1/32
        EOT
      }

      network "20-wg-two" {
        content = <<-EOT
          [Match]
          Name=wg-two

          [Network]
          Address=10.92.0.1/32
        EOT
      }
    }
  }

  component "tunnels" {
    source = component.recreate_tunnels

    inputs = {
      mtu_one  = 1300
      mtu_two  = 1380
      endpoint = "192.0.2.20:51821"
    }
  }
}
