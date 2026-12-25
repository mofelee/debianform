script "refresh_routes" {
  mode = "once"
  run  = "birdc reload out kernel4"
}

host "server1" {
  systemd {
    networkd {
      netdev "10-wg0" {
        netdev = {
          Name     = "wg0"
          Kind     = "wireguard"
          MTUBytes = 1380
        }
        wireguard = {
          PrivateKeyFile = "/etc/wireguard/wg0.key"
        }
        activation {
          recreate    = ["wg0"]
          reconfigure = ["wg0", "lan0"]
          post_reload = script.refresh_routes
        }
      }
    }
  }
}
