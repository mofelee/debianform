# 在 profile 中挂载 component，并在 host 上按需覆盖、替换或移除。

component "time_sync" {
  files {
    file "/etc/systemd/timesyncd.conf.d/50-fleet.conf" {
      content = "[Time]\nNTP=ntp.example.com\n"
    }
  }
}

component "node_exporter" {
  input "listen_address" {
    type = string
  }

  input "log_level" {
    type    = string
    default = "info"
  }

  files {
    file "/etc/default/node-exporter" {
      # target 指向最终 host，而不是声明挂载的 profile。
      content = "ARGS=\"--web.listen-address=${input.listen_address} --log.level=${input.log_level}\"\n# host: ${target.name}\n"
    }
  }
}

component "node_exporter_minimal" {
  files {
    file "/etc/default/node-exporter" {
      content = "ARGS=\"--collector.disable-defaults\"\n"
    }
  }
}

profile "baseline" {
  components = [component.time_sync]
}

profile "monitored" {
  imports = [profile.baseline]

  component "node_exporter" {
    source = component.node_exporter
    inputs = {
      listen_address = "127.0.0.1:9100"
      log_level      = "warn"
    }
  }
}

# 继承全部挂载。
host "server1" {
  imports = [profile.monitored]
}

# 只覆盖一个 input，source 和其他 input 继续继承。
host "server2" {
  imports = [profile.monitored]

  component "node_exporter" {
    inputs = {
      listen_address = "192.0.2.10:9100"
    }
  }
}

# 用 force() 替换挂载，用 unset() 移除挂载。
host "server3" {
  imports = [profile.monitored]

  component "node_exporter" {
    source = force(component.node_exporter_minimal)
  }

  component "time_sync" {
    source = unset()
  }
}
