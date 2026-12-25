# 用 for_each 按 map 的每个键挂载一次 component。
#
#   dbf validate -f examples/component-for-each.dbf.hcl
#   dbf plan -f examples/component-for-each.dbf.hcl --offline
#
# instance 地址包含键，例如 host.server1.components.proxy["web"]。
# 增删一个键不影响其他 instance。

locals {
  proxies = {
    web = { port = 8080, upstream = "127.0.0.1:3000" }
    api = { port = 8081, upstream = "127.0.0.1:4000" }
  }
}

component "proxy" {
  input "name" {
    type = string
  }

  input "port" {
    type = number
  }

  input "upstream" {
    type = string
  }

  files {
    file "config" {
      path    = "/etc/proxy/${input.name}.conf"
      content = "listen=${input.port}\nupstream=${input.upstream}\n"
    }
  }
}

# 从单独的 proxy_web 挂载迁移过来，不修改远端文件。
moved {
  from = component.proxy_web
  to   = component.proxy["web"]
}

host "server1" {
  component "proxy" {
    for_each = local.proxies
    source   = component.proxy

    inputs = {
      name     = each.key
      port     = each.value.port
      upstream = each.value.upstream
    }
  }
}
