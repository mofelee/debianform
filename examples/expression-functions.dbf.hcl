# DebianForm expression function example.
#
#   dbf validate -f examples/expression-functions.dbf.hcl
#   dbf plan -f examples/expression-functions.dbf.hcl --offline
#
# Both ends of two point-to-point links and the labels are derived from one
# prefix and one common map. Addresses use documentation prefixes.

locals {
  common_labels = { managed_by = "debianform" }
  labels        = merge(local.common_labels, { role = "router" })

  link_prefix   = "192.0.2.0/31"
  local_address = cidrhost(local.link_prefix, 0)
  peer_address  = cidrhost(local.link_prefix, 1)

  site_prefix_v6   = "2001:db8:10::/48"
  link_prefix_v6   = cidrsubnet(local.site_prefix_v6, 79, 1)
  local_address_v6 = cidrhost(local.link_prefix_v6, 0)
  peer_address_v6  = cidrhost(local.link_prefix_v6, 1)

  base_modules = ["dummy"]
}

component "link_info" {
  input "labels" {
    type = map(string)
  }

  input "peers" {
    type = list(string)

    validation {
      condition     = length(input.peers) == length(distinct(input.peers))
      error_message = "peers must not contain duplicates."
    }
  }

  files {
    file "/etc/link-info.conf" {
      content = join("\n", concat(
        [for name in keys(input.labels) : format("label.%s = %s", name, input.labels[name])],
        [for peer in sort(input.peers) : format("peer = %s", peer)],
        [""],
      ))
    }
  }
}

host "router1" {
  platform {
    distribution = "debian"
    version      = "13"
    architecture = "amd64"
    codename     = "trixie"
  }

  kernel {
    modules = concat(local.base_modules, ["tcp_bbr"])
  }

  systemd {
    networkd {
      enable = true

      netdev "10-link0" {
        section "identity" {
          name = "NetDev"
          settings = {
            Name = "link0"
            Kind = "dummy"
          }
        }
      }

      network "20-link0" {
        section "match" {
          name     = "Match"
          settings = { Name = "link0" }
        }
        section "ipv4" {
          name = "Address"
          settings = {
            Address = format("%s/31", local.local_address)
            Peer    = format("%s/31", local.peer_address)
          }
        }
        section "ipv6" {
          name = "Address"
          settings = {
            Address = format("%s/127", local.local_address_v6)
          }
        }
      }
    }
  }

  component "link" {
    source = component.link_info

    inputs = {
      labels = merge(local.labels, { site = "example" })
      peers  = [local.peer_address, local.peer_address_v6]
    }
  }
}
