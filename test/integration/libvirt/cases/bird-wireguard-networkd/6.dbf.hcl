# Existing tunnels that do not declare recreate yet.
component "plain_tunnels" {
  input "mtu_one" { type = number }
  input "mtu_two" { type = number }
  input "endpoint" { type = string }

  systemd {
    networkd {
      netdev "10-wg-one" {
        content = <<-EOT
          [NetDev]
          Name=wg-one
          Kind=wireguard
          MTUBytes=${input.mtu_one}

          [WireGuard]
          PrivateKeyFile=/etc/debianform-networkd-recreate/wg.key

          [WireGuardPeer]
          PublicKey=2Ra/MKyq6SNHwY2Zk7pFeJrpVxbL1g5pXHltd4xT5Co=
          AllowedIPs=10.91.0.10/32
          Endpoint=${input.endpoint}
        EOT
      }

      netdev "10-wg-two" {
        content = <<-EOT
          [NetDev]
          Name=wg-two
          Kind=wireguard
          MTUBytes=${input.mtu_two}

          [WireGuard]
          PrivateKeyFile=/etc/debianform-networkd-recreate/wg.key

          [WireGuardPeer]
          PublicKey=2Ra/MKyq6SNHwY2Zk7pFeJrpVxbL1g5pXHltd4xT5Co=
          AllowedIPs=10.92.0.10/32
          Endpoint=${input.endpoint}
        EOT
      }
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
    source = component.plain_tunnels

    inputs = {
      mtu_one  = 1420
      mtu_two  = 1420
      endpoint = "192.0.2.10:51820"
    }
  }
}
