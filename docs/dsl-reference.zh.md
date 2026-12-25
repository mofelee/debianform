# DebianForm DSL Reference

<p align="right"><a href="dsl-reference.md">English</a> | <strong>简体中文</strong></p>

本文档按当前实现列出 `.dbf.hcl` 的已支持指令、字段、默认值和限制。教程式用法见
[用户手册](user-manual/README.zh.md)；命令行选项见 [CLI 手册](cli.zh.md)；
能力状态见 [支持矩阵](support-matrix.zh.md)。

带 `<!-- dbf-test:... -->` 标记的示例会被 `go test ./cmd/dbf` 抽取到临时目录，
并运行标记中的命令验证。

## 顶层 Block

| Block | 用途 |
| --- | --- |
| `locals` | 定义本文件后续表达式可引用的 `local.<name>`。不支持 nested block。 |
| `variable "<name>"` | 声明外部变量。支持 CLI、环境变量和 var-file 赋值。 |
| `profile "<name>"` | 可复用 host 配置片段，可被 profile/host import。 |
| `component "<name>"` | 可复用资源模板，可带 typed input 和 artifact 安装。 |
| `moved` | 声明式地把 state 从一个 component instance address 迁移到另一个。 |
| `host "<name>"` | 目标主机配置入口。 |

`profile`、`component`、`host` 和显式挂载的 component instance 的 `<name>` 必须是合法的 HCL
native identifier。Unicode identifier 和首字符之后的连字符可用，例如 `主机一`、`edge-1`；空字符串、
`.`、`..`、FQDN、斜杠、引号或空白不能作为 label。host label 是稳定的逻辑名称，并会进入 resource
address 及默认 state/lock 文件名。远端 FQDN 或 IP 应写在 `ssh.host`，例如：

```hcl
host "web-prod" {
  ssh {
    host = "web.example.com"
  }
}
```

`profile` 和 `host` 都支持 `imports = [profile.name]`，导入顺序在前，当前 block 在后。
map 递归合并，list 去重追加，标量由后者覆盖。`profile` 不能声明
`system.hostname`、`platform.distribution`、`platform.version`、`platform.architecture`、
`platform.codename`。

`host` 和 `profile` 支持两种 component 挂载方式。简写会用 component 名作为 instance 名；显式写法可
自定义 instance 名并传入 input。

<!-- dbf-test:name=component-mount-syntax;commands=validate,plan-offline,component-inspect:base -->

```hcl
component "base" {
  input "key" {
    type    = string
    default = "default"
  }

  files {
    file "/etc/component-mount.txt" {
      content = input.key
    }
  }
}

host "short_component_mount" {
  components = [component.base]
}

host "custom_component_mount" {
  component "custom_name" {
    source = component.base
    inputs = {
      key = "value"
    }
  }
}
```

#### 用 for_each 重复挂载

在显式 `component` 挂载中使用 `for_each`，会为每个键创建一个 instance。只有这里支持
`for_each`，resource 和简写挂载不支持：

<!-- dbf-test:name=component-for-each-syntax;commands=validate,plan-offline -->

```hcl
locals {
  links = {
    a = { port = 51820 }
    b = { port = 51821 }
  }
}

component "network_link" {
  input "name" {
    type = string
  }

  input "port" {
    type = number
  }

  files {
    file "config" {
      path    = "/etc/links/${input.name}.conf"
      content = "port=${input.port}\n"
    }
  }
}

host "for_each_component_mount" {
  component "link" {
    for_each = local.links
    source   = component.network_link
    inputs = {
      name = each.key
      port = each.value.port
    }
  }
}
```

- `for_each` 接受 map、object，或 `toset(["a", "b"])` 这样的字符串 set。也接受元素互不重复的
  字符串 list，因为 local 和 variable 会把 set 保存为 list。对于 set，`each.value` 等于 `each.key`。
- `inputs` 和 `staging_root` 可以使用 `each.key` 和 `each.value`。所有 instance 的 `source` 相同。
  `for_each` 可以使用 local、variable 和函数，但不能使用 `target` 或 `self`。
- 键必须已知、非空且唯一，不能包含 NUL 字符。使用 sensitive 或 ephemeral 键会报错，整体为
  sensitive 的 map variable 也不能使用。值可以是 sensitive，并会继续脱敏。
- instance 地址包含带引号的键，例如 `host.server1.components.link["a"]...`，键中的特殊字符会转义。
  各 instance 相互独立：增加、修改或删除一个键不影响其他 instance。不使用 `for_each` 的挂载地址不变。
- 空集合不创建 instance。被移除的 instance 与其他被移除的资源一样销毁，`prevent_destroy` 仍会阻止销毁。
- 两个 instance 管理相同的路径、package 或 service 时会报错，与分别挂载时相同。请在名称和路径中使用
  `each.key`。artifact component 的 `install.path` 是固定的，因此每个 host 只能有一个这样的 instance。
- 在 profile 中，后面不带 `for_each` 的声明作用于全部继承的 instance：覆盖它们的 input，或全部移除。
  要在继承的挂载上增加或修改 `for_each`，必须使用 `source = force(component.name)`。

要把已有挂载转换为 `for_each` 且不产生远端变更，请为每个挂载添加一个 [`moved`](#moved) block。

#### 在 profile 中挂载 component

`profile` 支持同样的两种挂载写法。DebianForm 先按 import 顺序应用导入 profile 的挂载（包括
嵌套 import），再应用当前 block 的挂载。instance 名相同的声明会合并：

<!-- dbf-test:name=profile-component-mount-syntax;commands=validate,plan-offline -->

```hcl
component "time_sync" {}

component "node_exporter" {
  input "listen_address" {
    type = string
  }

  files {
    file "/etc/default/node-exporter" {
      content = "ARGS=--web.listen-address=${input.listen_address}\n"
    }
  }
}

component "node_exporter_minimal" {}

profile "monitored" {
  components = [component.time_sync]

  component "node_exporter" {
    source = component.node_exporter
    inputs = {
      listen_address = "127.0.0.1:9100"
    }
  }
}

host "override_input" {
  imports = [profile.monitored]

  component "node_exporter" {
    inputs = {
      listen_address = "192.0.2.10:9100"
    }
  }
}

host "replace_and_remove" {
  imports = [profile.monitored]

  component "node_exporter" {
    source = force(component.node_exporter_minimal)
  }

  component "time_sync" {
    source = unset()
  }
}
```

| 声明 | 对继承挂载的影响 |
| --- | --- |
| 省略 `source`，或 `source` 相同 | `inputs` 按 key 合并，后面的声明优先。 |
| `source` 不同 | 报错，并显示两处位置。 |
| `source = force(component.name)` | 替换整个挂载，包括其 `inputs` 和 `staging_root`。 |
| `source = unset()` | 移除挂载，不能同时声明其他属性。 |
| `inputs = { key = unset() }` | 丢弃继承的值，改用 input 的 default。 |
| `inputs = force({ ... })` | 替换全部继承的 input。 |
| `staging_root = "/path"` 或 `unset()` | 覆盖或丢弃继承的 staging root。 |

- input 的值整体替换。input 内部的 list、map 和 object 不会合并，`before()` / `after()` 不能用来
  覆盖继承的 input。
- 如果导入的 profile 都没有挂载该 instance，省略 `source` 或使用 `source = unset()` 会报错。
- 如果两个导入的 profile 用同一 instance 名挂载了不同 component，host 可用 `force()` 或
  `unset()` 解决冲突。
- 必填 input、类型和 validation 在合并后按 host 校验。component 中的 `target` 始终是最终 host。
- resource address 保持为 `host.<host>.components.<instance>...`。把未修改的挂载从 host 移到
  profile 不会产生 plan 变更；移除或替换挂载产生的删除与直接修改 host 时相同。
- 挂载涉及 profile 时，错误信息会列出 profile 和 host 的位置。

### moved

顶层 `moved` block 用于在 host component instance 改名时保留资源身份。两个端点都必须是
静态 component-root traversal：

<!-- dbf-test:name=moved-component-syntax;commands=validate,plan-offline -->

```hcl
component "bird_stack" {}

moved {
  from = component.bird2_babel
  to   = component.bird2_ospfv3
}

host "router1" {
  component "bird2_ospfv3" {
    source = component.bird_stack
  }
}
```

`from` 可以引用已经不再声明的 instance；对每台需要迁移 source state 的 host，`to` 必须是
replacement instance。变量、local、插值、函数调用、带引号的 address、resource leaf、
host-qualified 或跨 host 端点都会被拒绝。当前版本只支持 `component.<instance>` 和
`component.<instance>["<key>"]` root。

第二种写法表示 [`for_each`](#用-for_each-重复挂载) 挂载的一个 instance，可用于转换挂载、重命名键或转换回来：

```hcl
moved {
  from = component.link_a
  to   = component.link["a"]
}
```

不带键的 `component.link` 只表示未使用 `for_each` 的挂载，不表示它的全部 instance。要重命名 `for_each`
挂载的 label，请为每个键添加一个 block。

DebianForm 会为每台适用 host 把声明展开成同 host 的 prefix mapping，并保留每条 state key 的 suffix：

```text
host.router1.components.bird2_babel.*
  -> host.router1.components.bird2_ospfv3.*
```

move 只改变持久化 address，不会改远端 path、package name、service unit 或其他 provider identity。
仍只声明 source instance 的 host 会保持不变，因此可以分批 rollout。如果 source state 存在而同一
host 同时声明两个端点，配置有歧义并会被拒绝；source state 存在但没有 desired destination 时也会
在它落入 orphan 处理前失败。

self-move、重复 source、many-to-one、cycle 和重叠 prefix 都不合法。`old -> middle`、
`middle -> current` 这类无环历史 chain 受支持，并会确定性地解析到最终 destination。

`moved` block 是一次性迁移指令，不是永久 alias。必须保留到所有相关 host 都 apply 完成，且在线
plan/check 均不再显示 pending move。使用 `--host` 时尤其要注意：只迁移一台 host 就移除 block，
会让其余 host 失去迁移指令。确认所有 source prefix 都已消失、destination prefix 都已存在后，
移除 block 不会反向迁移 state。

`assert` 可出现在 `profile` 或 `host` 中：

<!-- dbf-test:name=assert-syntax;commands=validate,plan-offline -->

```hcl
host "assert_example" {
  system {
    hostname = "assert-example"
  }

  assert {
    condition = self.system.hostname != ""
    message   = "hostname must be set"
  }
}
```

assert 在合并后的 host spec 上求值，只能读取 `self`，当前支持 `contains()`。

## 变量和表达式

`variable` 字段：

| 字段 | 必填 | 默认 | 说明 |
| --- | --- | --- | --- |
| `type` | 是 | 无 | `string`、`number`、`bool`、`any`、`list(T)`、`set(T)`、`map(T)`、`object({...})`、`tuple([...])`。 |
| `default` | 否 | 无 | 不设置时必须由外部传值。 |
| `description` | 否 | `""` | inspect 输出用说明。 |
| `nullable` | 否 | `true` | `false` 时拒绝 `null`。 |
| `sensitive` | 否 | `false` | plan/state/错误中脱敏。 |
| `ephemeral` | 否 | `false` | 支持边界由各资源字段定义。`files.file.content` 通过 `content_version` 使用 write-only 语义；APT source/signing key 与 nftables content 当前拒绝 ephemeral。 |
| `const` | 否 | `false` | 当前作为变量元数据输出；不要依赖它阻止外部覆盖。 |
| `deprecated` | 否 | `""` | 外部显式传值时输出 warning。 |
| `validation` | 否 | 无 | 包含 `condition` 和 `error_message`。只能读取当前 `var.<name>`。 |

`component input` 字段与 variable 类似，但不支持 `ephemeral` 和 `const`，validation 只能读取
当前 `input.<name>`。component 资源表达式可读取 `input.<name>`、顶层 `var.<name>` 和
`target`；`target` 是挂载目标 host 的合并后 spec，常用字段包括 `target.name`、
`target.platform.distribution`、`target.platform.version`、`target.platform.architecture` 和
`target.platform.codename`。旧的
`target.system.architecture` / `target.system.codename` 已移除，继续使用会报错并提示迁移到
`target.platform.*`。

object type 中可使用 `optional(T)` 或 `optional(T, default)`：

<!-- dbf-test:name=variable-object-syntax;commands=validate,plan-offline,variable-inspect -->

```hcl
variable "settings" {
  type = object({
    port = number
    tls  = optional(bool, false)
  })

  default = {
    port = 8080
  }
}

host "variable_object_example" {
  files {
    file "/etc/settings.json" {
      content = jsonencode(var.settings)
    }
  }
}
```

顶层 variable 外部值来源、优先级和 sensitive 运行时来源见 [CLI 手册](cli.zh.md#通用配置选择)。

普通表达式支持 `path.module`、`local.<name>`、`var.<name>`，以及[函数](#函数)中列出的函数。在 `profile` 或 `host` 覆盖导入内容时，
可用 `force()` 覆盖 list，`before()` / `after()` 调整 list 合并顺序，`unset()` 移除
map/object 字段。

<!-- dbf-test:name=expression-and-merge-syntax;commands=validate,plan-offline;files=template.txt -->

```hcl
locals {
  modules = ["loop"]
}

variable "message" {
  type    = string
  default = "hello"
}

profile "base" {
  kernel {
    modules = ["tcp_bbr"]
    sysctl = {
      "net.core.default_qdisc" = "fq"
    }
  }
}

host "expression_example" {
  imports = [profile.base]

  kernel {
    modules = after(local.modules)
    sysctl = {
      "net.core.default_qdisc" = unset()
    }
  }

  files {
    file "/etc/expression-example.json" {
      content = jsonencode({
        module_dir = path.module
        message    = templatefile("template.txt", { message = var.message })
        modules    = toset(local.modules)
      })
    }
  }
}

host "force_example" {
  imports = [profile.base]

  kernel {
    modules = force(local.modules)
  }
}
```

### 函数

| 函数 | 普通表达式 | `templatefile()` 模板 | `validation` condition | `assert` condition |
| --- | --- | --- | --- | --- |
| `contains` | 是 | 是 | 是 | 是 |
| `merge`、`concat`、`length`、`keys`、`values`、`flatten`、`distinct`、`sort` | 是 | 是 | 是 | 否 |
| `join`、`split`、`format`、`replace`、`trimspace` | 是 | 是 | 是 | 否 |
| `cidrhost`、`cidrnetmask`、`cidrsubnet` | 是 | 是 | 是 | 否 |
| `toset` | 是 | 是 | 是 | 否 |
| `jsonencode` | 是 | 是 | 否 | 否 |
| `file`、`templatefile` | 是 | 否 | 否 | 否 |
| `startswith`、`endswith`、`alltrue`、`anytrue`、`regex`、`can`、`tostring`、`tonumber`、`tobool` | 否 | 否 | 是 | 否 |

普通表达式包括 locals、资源字段、component input、variable 和 input 的 default，以及变量文件中的表达式。

<!-- dbf-test:name=expression-functions;commands=validate,plan-offline -->

```hcl
locals {
  common_labels = { managed_by = "debianform" }
  labels        = merge(local.common_labels, { role = "router" })
  link_prefix   = "192.0.2.0/31"
  local_address = cidrhost(local.link_prefix, 0)
  peer_address  = cidrhost(local.link_prefix, 1)
}

host "function_example" {
  files {
    file "/etc/link.conf" {
      content = join("\n", concat(
        [for name in keys(local.labels) : format("%s=%s", name, local.labels[name])],
        ["local=${local.local_address}", "peer=${local.peer_address}", ""],
      ))
    }
  }
}
```

| 函数 | 结果 |
| --- | --- |
| `merge(map...)` | 合并为一个 map。后面的参数优先，不递归合并。 |
| `concat(list...)` | 按顺序连接为一个 list。 |
| `length(value)` | list、set 或 map 的元素数量，或字符串的字符数量。 |
| `contains(list, value)` | list 中是否有类型和值都相同的元素。 |
| `keys(map)`、`values(map)` | 按字典序排列的 key，或按 key 顺序排列的 value。 |
| `flatten(list)` | 展开所有嵌套 list 后的一个 list。 |
| `distinct(list)` | 去除重复元素，保留每个元素第一次出现的位置。 |
| `sort(list)` | 按字典序排列的字符串，因此 `"10"` 在 `"9"` 之前。 |
| `join(separator, list...)`、`split(separator, string)` | 把 list 连接为字符串，或把字符串拆分为 list。 |
| `format(spec, value...)` | 用 `%s`、`%d`、`%03d`、`%v` 等 `printf` 风格的格式生成字符串。 |
| `replace(string, substring, replacement)` | 替换所有匹配后的字符串。 |
| `trimspace(string)` | 去除首尾空白后的字符串。 |
| `cidrhost(prefix, number)` | 指定编号的地址。0 是第一个地址，负数从最后一个地址向前计数。 |
| `cidrnetmask(prefix)` | 地址形式的子网掩码。 |
| `cidrsubnet(prefix, newbits, number)` | 把前缀延长 `newbits` 位后，指定编号的子网。 |

这些函数遵循 Terraform 的行为，包括：

- `replace()` 把两端带斜杠的 substring 当作正则表达式。因此
  `replace(local.path, "/etc/", "/srv/")` 匹配的是 `etc`，而不是 `/etc/`；如需匹配斜杠，应写成
  `"/\\/etc\\//"`。
- CIDR 函数会清除前缀中的主机位，并支持 IPv4 和 IPv6。它们不保留网络地址或广播地址，因此 `/31` 和
  `/127` 的两个地址都可使用。

与 Terraform 的差异：

- `cidrnetmask()` 也接受 IPv6 前缀。
- 拒绝带前导零的 IPv4 段，例如 `192.0.02.0/24`。
- 在普通表达式和模板中，`toset()` 只接受不重复的非空字符串；在 validation 中，它会把元素转换为字符串并去重。

由 sensitive 或 ephemeral 值得到的结果会保留相应标记。在新生成的 map 或 list 中，只有相关元素带标记。
含有 sensitive 元素的 map 或 list 存入 local 后，读取该 local 的任何部分都会得到 sensitive 值。函数错误会显示
源码位置，但不显示参数值。

`force()`、`before()`、`after()` 和 `unset()` 是合并 modifier，不是函数。modifier 可以包裹函数调用，
例如 `after(concat(...))`，但不能作为函数参数。

## Host Domain

除特别说明外，下面的 domain 可出现在 `host` 和 `profile` 中；`component` 只能使用
`apt`、`packages`、`files`、`secrets`、`directories`、`groups`、`users`、`systemd`、`services`。

### Resource dependencies

带 label 的 `packages.package`、`files.file` 和 `services.service` resource 可使用
`depends_on`，其值是指向上述 resource 类型的静态 typed reference 列表。它只增加执行顺序：
apply 时先执行 dependency，destroy 时反向执行；dependency 发生变化不会触发 dependent resource。
如果真实文件变化需要触发 script operation，应使用 `files.file.on_change`。

```hcl
packages {
  package "cron" {
    conffile_policy = "keep"
  }
}

files {
  file "/etc/default/cron" {
    depends_on = [package.cron]
    content    = "READ_ENV=\"yes\"\n"
  }
}

services {
  service "cron" {
    package    = "cron"
    depends_on = [file["/etc/default/cron"]]
    enabled    = true
    state      = "running"
  }
}
```

reference 标识 declaration，而不是展开后的 graph-address 字符串。它会在 profile merge 和
component instantiation 后解析，再以稳定的 host-scoped address 进入 plan 和 state。
`install = ["cron"]` 形式的 list package 不能被引用；需要显式排序时应改为带 label 的
`package` block。未知、动态、跨 scope、sensitive、ephemeral 和跨 host reference 会带 source
location 被拒绝。显式 edge 会和 inferred edge 去重，cycle 会报告完整路径，不相关资源仍可并行。

`depends_on` entry 还可以用 `artifact["<installed-path>"]` 引用同一 host 上另一个 component
安装的 artifact。这是唯一支持的跨 scope reference：它在 component instantiation 之后按安装
路径在整个 host 上解析，因此可复用的 runtime component 可以严格排在安装它所运行二进制的
component 之后。路径必须恰好匹配一个 component 的 `install.path`；未知或歧义路径会带 source
location 被拒绝。解析后的 address 是 host-scoped 且稳定的，destroy 时会像其他 dependency
一样反向执行。

```hcl
component "udp2raw" {
  # ... binary artifact，install.path = "/usr/local/bin/udp2raw"
}

component "transport" {
  input "link" {
    type = string
  }

  services {
    service "transport" {
      name       = "transport-${input.link}"
      depends_on = [artifact["/usr/local/bin/udp2raw"]]
      state      = "running"
    }
  }
}
```

wave 内的执行顺序是未定义的。彼此之间没有 dependency edge 的 resource 可以任意顺序运行，
因此不要依赖声明顺序或 address 排序。当某个 resource 必须观察到另一个 resource 的结果时，
应添加 `depends_on`。

DebianForm 仍会推断 APT repository 到 cache refresh 到 package、
`services.service.package` dependency 以及 provider-specific activation 等领域关系。
`depends_on` 只用于补充无法推断的排序；它与阻止删除而非控制顺序的
`lifecycle.prevent_destroy` 相互独立。

### ssh

`host`/`profile` 可用。默认 `host = host block label`、`port = 22`、`user = "root"`。
`user` 只能省略、设为空字符串或 `"root"`。

| 字段 | 说明 |
| --- | --- |
| `host` | SSH 连接名或地址。 |
| `port` | SSH 端口。 |
| `user` | 管理用户；当前只支持 root。 |
| `identity_file` | SSH identity file 路径。 |

### state

`host`/`profile` 可用。默认：

```text
/var/lib/debianform/state/<host>.json
/var/lock/debianform/state/<host>.lock
```

| 字段 | 说明 |
| --- | --- |
| `path` | 远端 state JSON 路径。 |
| `lock_path` | 远端 state lock 路径。 |

### staging

`host`/`profile` 可用。可选的 block 用来选择 component 构建和解压 workspace 的远端根目录：

| 字段 | 说明 |
| --- | --- |
| `root` | 非空的远端绝对路径，用作 host/profile 的 component staging root。 |

```hcl
profile "large_artifacts" {
  staging {
    root = "/var/lib/debianform/staging"
  }
}
```

显式挂载的 component 可用绝对路径 `staging_root` 覆盖该值。优先级依次为 component instance、
host/profile、operation 默认值。未配置 root 时，binary 解压和 source build 保留远端 `mktemp`
默认行为；archive install 则在目标父目录下 staging，使最终 move 保持在目标文件系统上。

Staging 只是 provider 执行策略，不改变资源身份或 desired state，因此只修改 staging 路径不会
重新安装已收敛的 artifact。工作目录保持私有，并在成功或失败后删除。workspace operation
失败时会报告所选 staging 路径及其可用空间。

### system

`host` 可用。`profile` 只能设置 `timezone`、`locale`；`hostname` 是 host-only。
`hostname` 是期望托管的系统 hostname；省略时 DebianForm 不管理远端 hostname。
`timezone` 和 `locale` 也是 desired state；显式声明后 DebianForm 会在在线 `plan` / `apply` /
`check` 中检测和收敛远端主机。省略时不管理，不会把远端重置为默认值。
`architecture` 和 `codename` 不属于 `system`；旧的 `system.architecture` /
`system.codename` 已移除，继续使用会报错并提示迁移到 `platform`。

| 字段 | 说明 |
| --- | --- |
| `hostname` | 期望托管的系统 hostname；省略表示不管理 hostname。 |
| `timezone` | 期望系统 timezone，例如 `UTC`、`Asia/Shanghai`；必须是目标主机 `/usr/share/zoneinfo` 中存在的相对名称。 |
| `locale` | 期望系统默认 locale，即 `/etc/default/locale` 中的 `LANG`，例如 `C.UTF-8`、`en_US.UTF-8`。DebianForm 会在需要时安装/生成 locale，并保留未管理的 `LC_*` 行。 |

### platform

`host` 可用，`profile` 不可用。描述目标主机 platform facts，主要用于离线 plan、assert、
目标 allowlist 校验、Docker 官方源和按架构选择的 component source。在线 `plan` / `apply` /
`check` 会探测这些 facts；真实主机配置通常不需要手写。显式声明的字段是 assertion，与探测值
不一致会在 provider observation 或 mutation 前失败。

| 字段 | 说明 |
| --- | --- |
| `distribution` | `/etc/os-release` identity，例如 `debian` 或 `ubuntu`；不能从 codename 推断。 |
| `version` | 发行版版本，例如 Debian `12`/`13` 或 Ubuntu `24.04`/`26.04`。 |
| `architecture` | dpkg architecture，例如 `amd64`、`arm64`。 |
| `codename` | 发行版 codename，例如 `bookworm`、`trixie`、`noble` 或 `resolute`。 |

Ubuntu 发行版分派的离线 plan 必须声明完整四元组：

```hcl
platform {
  distribution = "ubuntu"
  version      = "24.04"
  architecture = "amd64"
  codename     = "noble"
}
```

Ubuntu 26.04 使用同一字段结构，把 `version/codename` 改为 `26.04/resolute`。为兼容已有
Debian fixture，离线配置省略 `distribution/version` 时仍保留历史 Debian repository 默认；
该兼容不会从 `noble` 或 `resolute` 等 codename 猜测 Ubuntu。

### kernel

`host`/`profile` 可用。

| 字段 | 说明 |
| --- | --- |
| `modules` | 非空字符串列表；每项加载并持久化为 kernel module。 |
| `sysctl` | map(string)；每项写入持久化 sysctl 并应用运行时值。 |

### packages

`host`、`profile`、`component` 可用。

| 写法 | 说明 |
| --- | --- |
| `install = ["curl"]` | 安装 package。 |
| `package "<name>" { repositories = ["repo"] }` | 安装 package，并依赖指定 `apt.repository`。 |

带 label 的 `package` block 还支持 `depends_on` 和 `conffile_policy`。行为默认值为
`"keep"`，向 dpkg 传递 `--force-confdef` 和 `--force-confold`；`"replace"` 通过
`--force-confnew` 选择 package maintainer 版本；`"error"` 会在安装前拒绝已修改或缺失的
registered conffile，并关闭 APT stdin，确保不会等待无人回答的 prompt。显式策略变化会计划一次
package update。

`package` block 可带 `lifecycle { prevent_destroy = true }`。

### apt

`host`、`profile`、`component` 可用。

`repository "<name>"` 字段：

| 字段 | 必填 | 默认 | 说明 |
| --- | --- | --- | --- |
| `uris` | present 时是 | 无 | 非空字符串列表。 |
| `suites` | present 时是 | 无 | 非空字符串列表。 |
| `components` | present 时是 | 无 | 非空字符串列表。 |
| `architectures` | 否 | `[]` | deb822 Architectures。 |
| `ensure` | 否 | `"present"` | `"present"` 或 `"absent"`。 |
| `signing_key` | 否 | 无 | nested block；present 时若声明 signing_key，需提供 `url` 或 `content`。 |

`signing_key` 字段：

| 字段 | 说明 |
| --- | --- |
| `url` | 下载 key；必须同时提供 `sha256`。 |
| `content` | 内联 key 内容；引用 sensitive 值时自动脱敏；当前不支持 ephemeral 值。若同时提供 `sha256` 会校验内容摘要。 |
| `sha256` | 64 位 hex。 |
| `path` | keyring 路径；默认 `/etc/apt/keyrings/<safe-name>.asc`。 |

`source_file "<label>"` 字段：

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `path` | 无 | 必须是绝对路径。 |
| `content` / `source` | 无 | present 时必须二选一；`content` 引用 sensitive 值时自动脱敏，当前不支持 ephemeral 值；`source` 相对配置文件目录解析。 |
| `owner` | `"root"` | 文件 owner。 |
| `group` | `"root"` | 文件 group。 |
| `mode` | `"0644"` | 四位八进制字符串。 |
| `ensure` | `"present"` | `"present"` 或 `"absent"`。 |
| `on_destroy` | `"keep"` | `"keep"` 或 `"restore"`；sensitive content 不支持 `"restore"`，避免在 state 中保存待恢复明文。 |

`repository` 和 `source_file` 都支持 `lifecycle { prevent_destroy = true }`。

### files

`host`、`profile`、`component` 可用。

`file "<path-or-label>"` 字段：

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `path` | label | label 不是绝对路径时必须显式设置。最终路径必须是绝对路径。 |
| `content` / `source` | 无 | present 时必须二选一。 |
| `content_version` | `""` | `content` 含 ephemeral 值时必填，用于 write-only 变更判断。 |
| `owner` | `"root"` | 文件 owner。 |
| `group` | `"root"` | 文件 group。 |
| `mode` | `"0644"` | 四位八进制字符串。 |
| `ensure` | `"present"` | `"present"` 或 `"absent"`。 |
| `sensitive` | `false` | 明确脱敏；含 sensitive/ephemeral 内容时会自动脱敏。 |
| `depends_on` | `[]` | 必须在该文件之前 apply 的静态 package/file/service reference，或跨 component 的 `artifact["<path>"]` reference。 |
| `on_change` | 无 | 仅 component 内可用；可引用 component-local 或根 script，实际变化时生成并执行 operation。 |

支持 `lifecycle { prevent_destroy = true }`。

### secrets

`host`、`profile`、`component` 可用，但属于兼容旧写法；新配置优先使用
`variable + files.file content + content_version`。

`file "<path-or-label>"` 字段：

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `path` | label | 最终路径必须是绝对路径。 |
| `source` | 无 | present 时必填；相对配置文件目录解析。 |
| `owner` | `"root"` | 文件 owner。 |
| `group` | `"root"` | 文件 group。 |
| `mode` | `"0600"` | 四位八进制字符串。 |
| `ensure` | `"present"` | `"present"` 或 `"absent"`。 |

支持 `lifecycle { prevent_destroy = true }`。使用时会输出 deprecation warning。

### directories

`host`、`profile`、`component` 可用。

`directory "<absolute-path>"` 字段：

| 字段 | 默认 |
| --- | --- |
| `path` | Label | 要管理的绝对路径。当 label 不是绝对路径时必须显式指定。 |
| `owner` | `"root"` |
| `group` | `"root"` |
| `mode` | `"0755"` |
| `ensure` | `"present"` |

支持 `lifecycle { prevent_destroy = true }`。

### groups

`host`、`profile`、`component` 可用。

`group "<name>"` 字段：

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `gid` | `""` | 可选 gid。 |
| `system` | `false` | 创建 system group。 |
| `ensure` | `"present"` | `"present"` 或 `"absent"`。 |

支持 `lifecycle { prevent_destroy = true }`。

### users

`host`、`profile`、`component` 可用。

`user "<name>"` 字段：

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `uid` | `""` | 可选 uid。 |
| `home` | `""` | 可选 home。 |
| `shell` | `""` | 可选 shell。 |
| `group` | `""` | primary group；非同名 group 必须被声明。 |
| `groups` | `[]` | supplementary groups。 |
| `system` | `false` | 创建 system user。 |
| `ssh_authorized_keys` | `[]` | authorized keys 列表。 |
| `ensure` | `"present"` | `"present"` 或 `"absent"`。 |

支持 `lifecycle { prevent_destroy = true }`。

### systemd

`host`、`profile`、`component` 可用。

`unit "<name>"` 管理原始 unit 文件，路径固定为 `/etc/systemd/system/<name>`。

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `name` | Label | 解析后的 unit 文件名，可插值 component input；省略时使用 block label。 |
| `content` / `source` | 无 | present 时必须二选一。 |
| `owner` | `"root"` | 文件 owner。 |
| `group` | `"root"` | 文件 group。 |
| `mode` | `"0644"` | 四位八进制字符串。 |
| `ensure` | `"present"` | `"present"` 或 `"absent"`。 |

`service_unit "<name>"` 生成或管理 `.service` unit，unit 名会自动补 `.service`。

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `name` | Label | 解析后的 service unit 基础名，可插值 component input；值中不含点时自动补 `.service`。 |
| `content` / `source` | 无 | raw unit 模式；不能和结构化字段混用。 |
| `description` | unit 名去掉 `.service` | `[Unit] Description=`。 |
| `run` | 无 | 结构化模式必填；字符串或 argv 字符串列表。 |
| `type` | 无 | `simple`、`exec`、`forking`、`oneshot`、`dbus`、`notify`、`notify-reload`、`idle`。 |
| `user` / `group` | 无 | `[Service] User=` / `Group=`。 |
| `working_dir` | 无 | `[Service] WorkingDirectory=`。 |
| `environment` | `{}` | map(string)，渲染为 `Environment=`。 |
| `restart` | 无 | `no`、`on-success`、`on-failure`、`on-abnormal`、`on-watchdog`、`on-abort`、`always`。 |
| `restart_delay` | 无 | `[Service] RestartSec=`。 |
| `change_action` | 无 | unit 变化且 daemon-reload 完成后执行 `restart`、`reload` 或 `try-restart`；inactive 服务保持 stopped。 |
| `wants` / `after` | `[]` | `[Unit] Wants=` / `After=`。 |
| `wanted_by` | `["multi-user.target"]` | `[Install] WantedBy=`；空列表会省略 Install section。 |
| `stdout` / `stderr` | 无 | StandardOutput/StandardError。 |
| `owner` | `"root"` | unit 文件 owner。 |
| `file_group` | `"root"` | unit 文件 group。 |
| `mode` | `"0644"` | 四位八进制字符串。 |
| `ensure` | `"present"` | `"present"` 或 `"absent"`。 |

`unit` 和 `service_unit` 支持 `lifecycle { prevent_destroy = true }`。

`change_action` 只用于 `service_unit`，raw 和 structured 模式都支持。对应 operation 会明确显示在
plan 中。执行图先写 unit，再运行 `systemctl daemon-reload`，仅对 active 服务执行所选动作，最后
才收敛匹配的 `services.service`。因此新建的 inactive unit 会由 `state = "running"` 启动一次，不会
额外 restart。动作失败会使 apply 失败，并在下一次 apply 中继续处于 pending 状态。使用 `reload`
时 unit 必须支持 reload。

#### systemd.networkd

`systemd { networkd { ... } }` 支持生成 networkd 文件并管理 `systemd-networkd.service`。该
provider 为 Preview。Ubuntu 仅允许 operator 预先准备的原生 networkd 目标；active Netplan
ownership 会在变更前被拒绝。

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `enable` | `null` | 是否启用 systemd-networkd。 |

每个 `netdev` 或 `network` 必须只使用一种内容形式：兼容属性、通用
`section "<identity>"` block，或一个 raw `content`/`source` 属性。三种形式互斥。现有兼容语法
和 resource address 继续受支持。

`netdev "<label>"` 字段：

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `path` | `/etc/systemd/network/<label>.netdev` | 必须是绝对路径。 |
| `netdev` | `{}` | 渲染为 `[NetDev]` 的兼容形式；present 时必须含 `Name` 和 `Kind`。 |
| `wireguard` | `{}` | 渲染为 `[WireGuard]` 的兼容形式；不允许 inline `PrivateKey`，应使用 `PrivateKeyFile`。 |
| `wireguard_peer "<label>"` | 无 | 渲染为 `[WireGuardPeer]` 的兼容 block；不允许 inline `PresharedKey`。 |
| `section "<identity>"` | 无 | 通用 structured section；必须有一个包含 `Name`、`Kind` 的 `[NetDev]`。 |
| `content` / `source` | 无 | raw escape hatch，只能设置一个；raw netdev 必须含 `[NetDev]` 的 `Name`、`Kind`。 |
| `sensitive` | `false` | 标记 raw 内容为 sensitive；引用 sensitive expression 时自动启用。 |
| `activation` | 无 | shared reload 前后可选的 recreate、reconfigure 和 post-reload 行为。 |
| `owner` / `group` | `"root"` / `"root"` | 文件 owner/group。 |
| `mode` | `"0644"` | 四位八进制字符串；sensitive generic/raw 内容默认为 `"0600"`。 |
| `ensure` | `"present"` | `"present"` 或 `"absent"`。 |

`network "<label>"` 字段：

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `path` | `/etc/systemd/network/<label>.network` | 必须是绝对路径。 |
| `match` | `{}` | 渲染为 `[Match]` 的兼容形式；present 时必填。 |
| `network` | `{}` | 渲染为 `[Network]` 的兼容形式；present 时必填。 |
| `section "<identity>"` | 无 | 通用 structured section；多个 identity 可渲染相同 section 名。 |
| `content` / `source` | 无 | raw escape hatch，只能设置一个；`source` 相对声明文件解析。 |
| `sensitive` | `false` | 标记 raw 内容为 sensitive；引用 sensitive expression 时自动启用。 |
| `activation` | 无 | shared reload 后可选的 reconfigure 和 post-reload 行为。 |
| `owner` / `group` | `"root"` / `"root"` | 文件 owner/group。 |
| `mode` | `"0644"` | 四位八进制字符串；sensitive generic/raw 内容默认为 `"0600"`。 |
| `ensure` | `"present"` | `"present"` 或 `"absent"`。 |

通用 `section "<identity>"` 字段：

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `name` | 无 | 必填的实际 section 名；block label 是稳定 DebianForm identity，不会渲染。 |
| `settings` | 无 | 必填 map；value 可为 string、number、bool、null 或 scalar list。 |

通用 section 按声明顺序渲染。setting key 按字典序输出；list 按顺序重复 key；bool 渲染为
`yes`/`no`；null 被省略。语法有效但未知的 section 名和 setting 可用。name、key、scalar value
会拒绝换行/NUL 注入。generic inline `PrivateKey` 或 `PresharedKey` 必须来自 sensitive expression；
仍推荐 file-backed directive。不支持 ephemeral value。

`activation` 字段：

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `recreate` | `[]` | 仅用于 `netdev`。reload 前删除该 netdev 的这些链路，使 networkd 用新内容重新创建。 |
| `reconfigure` | `[]` | interface name 会 union、去重、排序，并在 reload 后运行 `networkctl reconfigure`。 |
| `post_reload` | 无 | `script.<name>` 或 `global.script.<name>`；script 必须为无 output 的 `mode = "once"`。 |

changed file 在 host 上共享一次 reload。删除 netdev 的 runtime link 在 reload 后移除；随后按确定
顺序 reconfigure，最后每个 declaration-identity post-reload script 运行一次。没有相关变更就不会
activation；`check` 只观察；offline plan 会展示 operation graph。两类 resource 都支持
`lifecycle { prevent_destroy = true }`。

##### 重建链路

networkd 不会把所有 netdev 设置应用到已存在的链路。`networkctl reconfigure` 会刷新地址和路由，但新的
WireGuard MTU 或 peer endpoint 可能不生效，尽管磁盘文件已经正确。`recreate` 用于处理这类变更：

<!-- dbf-test:name=networkd-recreate;commands=validate,plan-offline -->
```hcl
host "router1" {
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
          recreate = ["wg0"]
        }
      }
    }
  }
}
```

netdev 文件内容变化时，apply 会写入所有变更文件，删除列表中已存在的链路，只 reload 一次 networkd，
为每条链路最多等待 30 秒，然后执行 reconfigure operation 和 post-reload script。plan 在 reload
operation 中显示删除动作，并为每条链路显示一个 `recreate["<link>"]` operation。

- **链路上的流量会中断**，链路上不由 networkd 管理的内容（例如手动添加的地址和路由）也会丢失。
  如果 DebianForm 的 SSH 连接经过该链路，apply 可能断开连接。删除和 reload 在同一条远端命令中执行，
  因此 networkd 仍会重建链路；但如果新配置无法恢复隧道，你将无法登录。请使用其他路径或保留
  console 访问。
- 只接受由该 netdev 创建的链路：`[NetDev]` 的 `Name`，以及 `veth`、`vxcan` 的 `[Peer]` `Name`。
  networkd 通过底层链路创建的类型会被拒绝，例如 `vlan`、`macvlan` 和未设置 `Independent=yes` 的
  tunnel，因为 reload 不会恢复它们。
- 同时出现在 `recreate` 和 `reconfigure` 中的链路，在需要重建时只重建，因为 networkd 会从头配置新
  链路；其他情况下执行 reconfigure。
- 只修改 owner、group 或 mode，adopt 已有文件，以及新增 `recreate` 都不会重建链路。如果链路此前已经
  错过变更，请手动执行一次 `ip link delete`，再执行 `networkctl reload`。
- 如果链路未按时恢复，apply 会失败，且不会执行 reconfigure operation 和 script。即使文件已经一致，
  下一次 apply 也会继续未完成的工作，并且不会再次重建已经恢复的链路。在此之前，`check` 会报告该
  resource 有变更。
- `check` 比较文件，而不是运行时的值，因此无法发现在 DebianForm 之外修改的 MTU 或 endpoint。
- `ensure = "absent"` 会删除链路，此时 `recreate` 不起作用。重命名 netdev 不会删除旧名称的链路。

完整用法见可运行的 [BIRD-owned WireGuard 示例](../examples/bird-wireguard-networkd.dbf.hcl)、
[迁移指南](networkd-migration.zh.md)和[通用化契约](networkd-generalization-contract.zh.md)。

### services

`host`、`profile`、`component` 可用。

`service "<name>"` 字段：

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `name` | Label | 解析后的 service 名，可插值 component input；unit 名会自动补 `.service`。 |
| `package` | `""` | 可选 package 依赖。 |
| `depends_on` | `[]` | 必须在该 service 之前 apply 的静态 package/file/service reference，或跨 component 的 `artifact["<path>"]` reference。 |
| `enabled` | `null` | `true`/`false` 时管理 enablement；省略则不管理。 |
| `state` | `""` | `running`、`stopped`、`restarted`、`reloaded`；省略则不管理运行状态。 |

service unit 名会自动补 `.service`。支持 `lifecycle { prevent_destroy = true }`。

### 名称覆盖

`files.file.path`、`secrets.file.path`、原生 networkd 的 `path` 字段、
`nftables.file.path`、`directories.directory.path`、`systemd.unit.name`、
`systemd.service_unit.name` 和 `services.service.name` 都会覆盖由 block label 推导的资源标识。

覆盖值在声明该 block 的作用域中求值。位于 component 内时按挂载实例逐个求值，因此
`"demo-${input.tag}"` 这样的表达式会为每个实例生成不同资源，而 block label 保持不变。resource
address 以及生成的文件、unit、service 名使用解析后的值，而不是表达式本身。两个挂载解析到
同一名称时，仍会以现有的 conflict 诊断失败。

### nftables

`host`、`profile` 可用。

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `enable` | `null` | 是否启用 nftables service。 |

`main { ... }` 管理 `/etc/nftables.conf`，`file "<label>" { ... }` 默认管理
`/etc/nftables.d/<label>.nft`。两者字段相同：

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `path` | 见上 | 必须是绝对路径。 |
| `content` / `source` | 无 | present 时必须二选一；`content` 引用 sensitive 值时自动脱敏，当前不支持 ephemeral 值。 |
| `owner` | `"root"` | 文件 owner。 |
| `group` | `"root"` | 文件 group。 |
| `mode` | `"0644"` | 四位八进制字符串。 |
| `ensure` | `"present"` | `"present"` 或 `"absent"`。 |
| `sensitive` | `false` | 显式要求输出脱敏；`content` 引用 sensitive 值时会自动启用。 |
| `validate` | `true` | 触发 `nft -c -f`。 |
| `activate` | `true` | 触发 nftables reload/activate。 |

支持 `lifecycle { prevent_destroy = true }`。

### docker

`host` 可用。

顶层字段：

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `enable` | `false` | 启用 Docker Engine 管理。 |
| `users` | `[]` | 加入 `docker` supplementary group 的用户列表。 |

`package` block 字段：

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `source` | `"official"` | `"official"`、`"none"`、`"custom"`。省略时使用 Docker 官方 APT 源。 |
| `channel` | `"stable"` | 当前只实际使用 stable。 |
| `version` | `null` | 已解析但版本 pinning 尚未实现。 |
| `repository_url` | 根据已验证 distribution 选择 `linux/debian` 或 `linux/ubuntu` | 仅 `source = "official"` 可用；替换 Docker official APT repository base URL。 |
| `gpg_url` | 根据已验证 distribution 选择对应 official repository 的 `/gpg` | 仅 `source = "official"` 可用；替换 Docker official APT signing key URL。 |
| `gpg_sha256` | 默认 `gpg_url` 时为 Docker official key SHA256；自定义 `gpg_url` 时为空 | 仅 `source = "official"` 可用；可选。自定义 `gpg_url` 时不会自动套用官方 SHA，可显式设置此字段启用 checksum 校验。 |
| `remove_conflicts` | `"auto"` | `"auto"`、`true`/`"true"`、`false`/`"false"`。 |

Aliyun Docker official APT 镜像示例：

```hcl
docker {
  package {
    repository_url = "https://mirrors.aliyun.com/docker-ce/linux/debian"
    gpg_url        = "https://mirrors.aliyun.com/docker-ce/linux/debian/gpg"
  }
}
```

默认 official source 使用在线 facts 或完整离线 platform tuple 选择 Debian/Ubuntu URL，不能从
codename 猜测发行版。显式 `repository_url` / `gpg_url` 不会自动从 Debian mirror 改写为 Ubuntu。
Ubuntu 26.04 必须选择 `linux/ubuntu` 和 `resolute` suite；不得静默回退到 24.04 的 `noble`。
这些字段只控制 Docker Engine 官方 APT 源和 signing key，不是 Docker registry mirror。它们和
`get.docker.com --mirror` 的目标相近，都是让 Docker 安装来源使用镜像站；区别是 DebianForm
不会运行 `get.docker.com` 安装脚本，而是声明式管理 APT source、key、package、service 和 state。
自定义 `gpg_url` 且省略 `gpg_sha256` 时，DebianForm 不校验 key 文件内容的 checksum；需要内容校验和
key 内容漂移检测时应设置 `gpg_sha256`。

`service` block 字段：

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `enable` | `true` | 管理 docker.service enablement。 |
| `state` | `"running"` | `"running"` 或 `"stopped"`。 |

`daemon { settings = {...} }` 会生成 `/etc/docker/daemon.json`；settings 必须是 JSON-compatible
map，不能含 sensitive/ephemeral 值。

`compose "<name>"` 字段：

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `enable` | `true` | 是否管理该 Compose project。 |
| `state` | `"running"` | `"running"`、`"stopped"`、`"absent"`。 |
| `directory` | 无 | enable 时必须是绝对路径。 |
| `project` | compose label | Docker Compose project 名。 |
| `pull` | `"missing"` | `"never"`、`"missing"`、`"always"`。 |
| `recreate` | `"auto"` | `"auto"`、`"always"`、`"never"`。 |
| `remove_orphans` | `false` | 是否移除 orphan container。 |
| `after` | `["docker.service", "network-online.target"]` | 生成 service unit 的 After。 |
| `wanted_by` | `["multi-user.target"]` | 生成 service unit 的 WantedBy。 |

`compose.file` 必须恰好一个，不能带 label；`env_file "<label>"` 可有多个。二者字段：

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `path` | 无 | 必须是绝对路径。 |
| `content` / `source` | 无 | 必须二选一。 |
| `owner` | `"root"` | 文件 owner。 |
| `group` | `"root"` | 文件 group。 |
| `mode` | file `"0644"`，env_file `"0600"` | 四位八进制字符串。 |

`file` 或任一 `env_file` 的内容变化时（无论来自 `content` 还是 `source`），plan 也会更新
`running` 状态的 project。apply 先写入文件并校验，再按配置的 `pull`、`recreate` 和
`remove_orphans` 选项执行 `docker compose up -d`。`recreate = "auto"` 时由 Compose 决定重建哪些
container；`"never"` 时现有 container 保留旧配置。只修改 `owner`、`group` 或 `mode` 不会更新
project。内容变化不会启动 `stopped` 或 `absent` 的 project，新内容在其再次运行时生效。
container 通过 bind mount 使用的其他文件不受跟踪。

`compose.service` 字段：

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `enable` | `true` | 是否生成并管理 systemd unit/service。 |
| `name` | `debianform-compose-<compose-label>` | unit base name，会自动补 `.service`。 |

Compose label、project、service name 必须以字母或数字开头，后续只能使用字母、数字、
`_`、`.`、`@`、`%`、`+`、`-`。

## Component Artifact

`component` 可只封装资源，也可声明 artifact 下载/构建/安装。artifact 相关字段：

| 字段/block | 说明 |
| --- | --- |
| `type` | `"binary"`、`"archive"`、`"file"`、`"ca_certificate"`、`"source"`。一旦声明 source/extract/build/install/version，`type` 必填。 |
| `version` | 进入 plan/state 的版本元数据。 |
| `source ["architecture"]` | 至少一个；可无 label 表示架构无关，或按 `platform.architecture` 选择。不能混用有 label 和无 label source。 |
| `extract` | `binary`、`archive`、`source` 可用；`archive` 必填。 |
| `build` | 仅 `source` 可用且必填。 |
| `install` | artifact component 必填。 |

`source` 字段：

| 字段 | 说明 |
| --- | --- |
| `url` | 非空 URL；可引用 `input.<name>`。 |
| `sha256` | 64 位 hex；可引用 `input.<name>`。 |

`source.url` 和 `source.sha256` 会在每个已挂载 component instance 上分别求值；求值发生在
该实例的 typed input 完成默认值填充、类型归一化和 validation 之后。依赖 input 的 component
模板可以保持未挂载状态，解析模板时不要求提供具体 input。该能力适用于 `binary`、`archive`、
`file`、`ca_certificate` 和 `source` artifact。资源地址仍由 host 和 component instance label
组成，因此切换 mirror 不会改变资源身份。

其他 artifact 属性，包括 `type`、`version`、`extract`、`build` 和 `install`，目前仍作为模板
元数据求值，不能引用 `input`。这是当前 artifact expression 的明确边界。

`staging_root` 只可用于显式挂载的 `component` block，且必须是非空的远端绝对路径。它会为该
component instance 覆盖所在 host/profile 的 `staging.root`。`components` list 中的简写挂载
使用 host/profile 值或 operation 默认值。

```hcl
component "tool" {
  input "download_url" {
    type     = string
    nullable = false
  }

  type = "binary"

  source {
    url    = input.download_url
    sha256 = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
  }

  install {
    path = "/usr/local/bin/tool"
  }
}

host "region_a" {
  component "tool" {
    source = component.tool
    inputs = {
      download_url = "https://mirror-a.example.invalid/tool"
    }
  }
}

host "region_b" {
  staging {
    root = "/var/lib/debianform/staging"
  }

  component "tool" {
    source       = component.tool
    staging_root = "/srv/debianform/tool-staging"
    inputs = {
      download_url = "https://mirror-b.example.invalid/tool"
    }
  }
}
```

任一 source 字段依赖 sensitive input 时，解析后的明文只保留在内存中的 provider payload。
HostSpec/graph JSON、text/JSON/HTML plan、state、diagnostic、debugger 输出和 cache metadata
只会出现脱敏值或派生 digest。非 sensitive 的 literal checksum 会继续使用原有的 content-addressed
cache 路径。

`extract` 字段：

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `format` | 从 URL 推断 | `binary`: `zip`、`tar.gz`、`tar.xz`、`bz2`、`gz`；`archive`: `tar.gz`；`source`: `zip`、`tar.gz`、`tar.xz`。 |
| `strip_components` | `0` | 必须大于等于 0。 |
| `include` | `""` | `binary` 的 zip/tar 格式必填；`archive` 和 `source` 不支持。 |

`build` 字段：

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `commands` | 无 | 必须至少一个 argv list；不经过 shell 拼接。 |
| `packages` | `[]` | build package 列表。 |
| `working_dir` | `""` | 相对路径。 |
| `output` | 无 | 相对路径，必填。 |
| `source_name` | `""` | 单文件源码构建时的相对文件名。 |

`install` 字段：

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `path` | 无 | 必须是绝对路径。 |
| `owner` | `"root"` | 文件 owner。 |
| `group` | `"root"` | 文件 group。 |
| `mode` | `file`/`ca_certificate` 为 `"0644"`，其他为 `"0755"` | 四位八进制字符串。 |

`ca_certificate` 安装后会触发 `update-ca-certificates` operation。

### script / files.file.on_change

`script "<name>"` 可以声明在程序根部（与 `host`、`component` 同级），作为按目标 host
实例化的共享定义。不同 component 的文件可以引用同一个根声明：

<!-- dbf-test:name=shared-networkd-reload-syntax;commands=validate,plan-offline -->

```hcl
script "reload_networkd" {
  mode = "once"
  commands = [
    ["systemctl", "start", "systemd-networkd.service"],
    ["networkctl", "reload"],
  ]
}

component "wan" {
  files {
    file "/etc/systemd/network/20-wan.network" {
      content   = "[Match]\nName=enp1s0\n"
      on_change = script.reload_networkd
    }
  }
}

component "policy_route" {
  files {
    file "/etc/systemd/network/30-policy-routing.network" {
      content   = "[Match]\nName=enp2s0\n"
      on_change = script.reload_networkd
    }
  }
}

host "router1" {
  components = [component.wan, component.policy_route]
  platform {
    architecture = "amd64"
    codename     = "trixie"
  }
}
```

引用和遮蔽规则是确定的：

- `script.<name>` 优先解析当前 component 的本地声明；没有同名本地声明时解析根声明。
- `global.script.<name>` 始终显式解析根声明，可在本地同名声明存在时消歧。
- 聚合键是解析后的声明身份，不是 label 文本或命令内容。同一 host 上引用同一根声明的资源合并；
  不同声明即使命令相同也不合并；同一声明在不同 host 上分别实例化。

根 script 当前只允许 `mode = "once"`，支持与 component script 相同的 `interpreter`、
`outputs`、`run`、`content`、`commands` 字段。它可以读取 `var.<name>`、`local.<name>`
和每 host 的 `target`，但不能读取任何 component 专属的 `input.*`。根 script 是定义，
只有引用它的资源实际变化时才生成执行步骤；未引用或无触发变化时不会执行。稳定 operation
地址形如 `host.router1.script["reload_networkd"]`，其 `depends_on` 和 `triggered_by`
包含所有引用资源并去重。

上述 raw file 模式适合结构化 DSL 尚未覆盖的 `[Route]` / `[RoutingPolicyRule]` 等内容；
已有的 `systemd.networkd` 结构化资源仍使用 provider 自身的 host 级 reload 聚合，不需要此 hook。

component-local script 的既有语义保持不变：

component-local 的 `script "<name>"` 与 `files`、`services` 等 block 同级。
`files.file.on_change` 可引用本地 script：

<!-- dbf-test:name=component-script-on-change-syntax;commands=validate,plan-offline -->

```hcl
component "managed_app" {
  input "service_name" {
    type = string
  }

  script "reload" {
    mode        = "once"
    interpreter = ["/bin/sh", "-eu"]
    outputs     = ["/etc/managed-app/rendered.env"]
    run         = "cp /etc/managed-app/config.env /etc/managed-app/rendered.env && systemctl reload ${input.service_name}.service"
  }

  files {
    file "/etc/managed-app/config.env" {
      content   = "LISTEN_ADDR=127.0.0.1:8080\n"
      on_change = script.reload
    }
  }
}

host "app1" {
  component "app" {
    source = component.managed_app

    inputs = {
      service_name = "managed-app"
    }
  }
}
```

`script` 字段：

| 字段 | 必填 | 默认 | 说明 |
| --- | --- | --- | --- |
| `mode` | 否 | `"once"` | `"once"` 或 `"each"`。 |
| `interpreter` | 否 | `["/bin/sh", "-eu"]` | 非空 string list。 |
| `outputs` | 否 | `[]` | 脚本生成的普通文件路径列表；必须是绝对路径。 |
| `run` | 三选一 | 无 | 单条脚本命令字符串。 |
| `content` | 三选一 | 无 | 多行脚本文本。 |
| `commands` | 三选一 | 无 | 命令矩阵，例如 `[["systemctl", "reload", "app.service"]]`。 |

`run`、`content`、`commands` 必须且只能声明一个。component script 字段可读取 component
求值上下文里的 `input.<name>`、`var.<name>` 和 `target`。`host` / `profile` 不能声明
`script`，`files.file.on_change` 仍只能出现在 component 内。

component script 只有在被 `files.file.on_change` 或 networkd `activation.post_reload` 引用时才会执行；
声明 `outputs` 不会触发它。如果已挂载 component 中的某个 script 没有被该 component 的任何资源引用，
`validate`、`plan`、`check` 和 `apply` 会向 stderr 输出 warning：

```text
warning: site.dbf.hcl:2: component.example.script["never"] is never triggered
hint: reference it from files.file.on_change or networkd activation.post_reload
```

无论有多少 host 和挂载，每个 script 声明只警告一次，退出码不变。
`global.script.<name>` 触发的是根 script，而不是同名的 component script。
未挂载的 component 和未使用的根 script 不会产生 warning。

当前实现范围是 DSL 解析、validate、HostSpec 编译、ResourceGraph/plan operation 展示、
apply 脚本执行、`once` / `each` 触发语义、运行时触发上下文，以及 `outputs` 文件漂移检测。
完整脚本内容作为内部执行载荷传给 provider，不会出现在 plan text/json/html 中。

声明 `outputs` 后，apply 会在脚本执行完成后记录输出文件 hash；后续 check/plan 会在输出缺失、
变成目录、hash 漂移或脚本声明变化时重新触发该 script。`outputs` 只声明脚本副作用的检查边界，
不会让 DebianForm 直接写入或删除这些输出文件。

`mode = "once"` 时，同一轮 apply 中同一个 script 被多个实际变更文件触发也只运行一次。
`mode = "each"` 时，每个实际变更文件各运行一次；online plan 会为每个触发源显示唯一的
operation 地址，形如：

```text
host.app1.components.app.script["reload"].trigger["host.app1.components.app.files.file[\"/etc/app.conf\"]"]
```

脚本执行时会注入这些环境变量：

| 环境变量 | 说明 |
| --- | --- |
| `DBF_SCRIPT_NAME` | script 名称。 |
| `DBF_COMPONENT_NAME` | component instance 名称，不含 `for_each` 键；host-scoped 根 script 中为空字符串。 |
| `DBF_COMPONENT_KEY` | 不带引号的 `for_each` 键；未使用 `for_each` 时为空字符串。 |
| `DBF_TRIGGER_ADDRESS` | 当前触发资源地址；`each` 模式下总是单个地址。 |
| `DBF_TRIGGER_PATH` | 当前触发文件路径；`each` 模式下总是单个路径。 |
| `DBF_TRIGGER_ADDRESSES` | 当前 script 本轮触发地址列表，换行分隔。 |
| `DBF_TRIGGER_PATHS` | 当前 script 本轮触发文件路径列表，换行分隔。 |

如果脚本需要对每个文件单独处理，使用 `mode = "each"` 并读取 `DBF_TRIGGER_PATH`；如果只是
reload/restart 服务，通常使用默认的 `mode = "once"`。

## 综合示例

下面的示例覆盖当前主要 DSL 指令。它只用于本地 `validate` 和 `plan --offline`，
不会连接远端。

<!-- dbf-test:name=dsl-reference;commands=validate,plan-offline;files=token.txt,local-source.txt -->

```hcl
locals {
  app_dir = "/opt/reference-app"
}

variable "environment" {
  type        = string
  description = "Deployment environment."
  default     = "dev"
  nullable    = false

  validation {
    condition     = contains(["dev", "staging", "prod"], var.environment)
    error_message = "environment must be dev, staging, or prod."
  }
}

variable "runtime_token" {
  type        = string
  sensitive   = true
  ephemeral   = true
  default     = "not-a-real-secret-token"
  description = "Write-only runtime token."
}

profile "base" {
  system {
    timezone = "UTC"
    locale   = "C.UTF-8"
  }

  directories {
    directory "/opt/reference-app" {
      owner = "root"
      group = "root"
      mode  = "0755"
    }
  }

  files {
    file "/etc/reference-app/config.json" {
      content = jsonencode({
        environment = var.environment
        app_dir     = local.app_dir
      })
      mode = "0644"
    }
  }

  assert {
    condition = self.system.timezone == "UTC"
    message   = "base directory must be declared"
  }
}

component "app_sidecar" {
  input "port" {
    type        = number
    default     = 8080
    nullable    = false
    description = "Sidecar listen port."

    validation {
      condition     = input.port >= 1 && input.port <= 65535
      error_message = "port must be between 1 and 65535."
    }
  }

  files {
    file "/etc/reference-app/sidecar.env" {
      content = "PORT=${input.port}\n"
      mode    = "0644"
    }
  }

  services {
    service "reference-sidecar" {
      enabled = false
      state   = "stopped"
    }
  }
}

component "local_tool" {
  type    = "file"
  version = "1.0.0"

  source {
    url    = "file://local-source.txt"
    sha256 = "dbecfcfc1c83e7491897111315e80f6b9fabab3d144695cecb21bae7aeda8ba4"
  }

  install {
    path = "/usr/local/share/reference-tool.txt"
    mode = "0644"
  }
}

host "reference1" {
  imports = [profile.base]

  ssh {
    host          = "reference1"
    port          = 22
    user          = "root"
    identity_file = "~/.ssh/id_ed25519"
  }

  state {
    path      = "/var/lib/debianform/reference/state.json"
    lock_path = "/var/lock/debianform/reference/state.lock"
  }

  system {
    hostname = "reference1"
  }

  platform {
    architecture = "amd64"
    codename     = "trixie"
  }

  kernel {
    modules = ["tcp_bbr"]
    sysctl = {
      "net.core.default_qdisc" = "fq"
    }
  }

  apt {
    repository "reference" {
      uris       = ["https://repo.example.invalid/debian"]
      suites     = ["trixie"]
      components = ["main"]

      signing_key {
        content = "not-real-key\n"
        sha256  = "655e13e5db5c1ade95bc939d3d55d5f6d5f8d48f49ad436d3cdef1b962df8075"
      }
    }

    source_file "local" {
      path    = "/etc/apt/sources.list.d/local.sources"
      content = "Types: deb\nURIs: https://deb.debian.org/debian\nSuites: trixie\nComponents: main\n"
    }
  }

  packages {
    install = ["curl"]

    package "reference-tool" {
      repositories = ["reference"]

      lifecycle {
        prevent_destroy = true
      }
    }
  }

  groups {
    group "reference" {
      system = true
    }
  }

  users {
    user "reference" {
      system = true
      group  = "reference"
      home   = "/var/lib/reference"
      shell  = "/usr/sbin/nologin"
    }
  }

  files {
    file "/etc/reference-app/runtime-token" {
      content         = var.runtime_token
      content_version = "v1"
      mode            = "0600"
      sensitive       = true
    }

    file "/etc/reference-app/source-copy.txt" {
      source = "local-source.txt"
      mode   = "0644"
    }
  }

  secrets {
    file "/etc/reference-app/legacy-token" {
      source = "token.txt"
    }
  }

  systemd {
    unit "reference-raw.service" {
      content = "[Unit]\nDescription=Reference Raw\n[Service]\nExecStart=/bin/true\n"
    }

    service_unit "reference-app" {
      description = "Reference App"
      run         = ["/usr/bin/sleep", "infinity"]
      user        = "reference"
      group       = "reference"
      working_dir = "/var/lib/reference"
      restart     = "always"
      environment = {
        ENVIRONMENT = var.environment
      }
    }

    networkd {
      enable = true

      netdev "10-wg0" {
        netdev = {
          Name = "wg0"
          Kind = "wireguard"
        }
        wireguard = {
          PrivateKeyFile = "/etc/wireguard/wg0.key"
        }
        wireguard_peer "peer-a" {
          PublicKey  = "not-a-real-public-key"
          AllowedIPs = ["10.0.0.2/32"]
        }
      }

      network "20-wg0" {
        match = {
          Name = "wg0"
        }
        network = {
          Address = ["10.0.0.1/24"]
        }
      }
    }
  }

  services {
    service "reference-app" {
      enabled = true
      state   = "running"
    }
  }

  nftables {
    enable = true

    main {
      content = "flush ruleset\ninclude \"/etc/nftables.d/*.nft\"\n"
    }

    file "20-reference" {
      content = "table inet reference { chain input { type filter hook input priority 0; policy accept; } }\n"
    }
  }

  docker {
    enable = true

    package {
      remove_conflicts = false
    }

    service {
      enable = false
      state  = "stopped"
    }

    daemon {
      settings = {
        log-driver = "json-file"
        log-opts = {
          max-size = "10m"
        }
      }
    }

    users = ["reference"]

    compose "reference" {
      directory      = "/opt/reference-compose"
      project        = "reference"
      pull           = "never"
      recreate       = "never"
      remove_orphans = true

      file {
        path    = "/opt/reference-compose/compose.yaml"
        content = "services:\n  web:\n    image: debian:trixie-slim\n    command: sleep infinity\n"
      }

      env_file "app" {
        path    = "/opt/reference-compose/.env"
        content = "ENVIRONMENT=${var.environment}\n"
      }

      service {
        enable = false
      }
    }
  }

  component "sidecar" {
    source = component.app_sidecar
    inputs = {
      port = 9000
    }
  }

  components = [
    component.local_tool,
  ]

  assert {
    condition = self.platform.architecture == "amd64"
    message   = "reference example expects amd64"
  }
}
```
