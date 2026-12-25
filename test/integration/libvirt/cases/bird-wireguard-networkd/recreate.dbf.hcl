# Steps 6 to 10 change WireGuard netdevs that already have a runtime link. The
# peers use documentation addresses, so roaming cannot change an endpoint.
script "record_links" {
  mode = "once"
  run  = <<-SCRIPT
    set -eu
    cat /sys/class/net/wg-one/mtu /sys/class/net/wg-two/mtu | paste -s -d ' ' >> /var/lib/debianform-networkd-recreate/post-reload.log
  SCRIPT
}

component "recreate_tunnels" {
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
        activation {
          recreate    = ["wg-one"]
          reconfigure = ["wg-one"]
          post_reload = global.script.record_links
        }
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
        activation {
          recreate    = ["wg-two"]
          post_reload = global.script.record_links
        }
      }
    }
  }
}
