<p align="center">
  <img src="./logo.png" alt="DebianForm logo" width="320">
</p>

<p align="center">
  <a href="./README.md">English</a> | <strong>简体中文</strong>
</p>

# DebianForm

DebianForm 是一个以 Debian 为主、兼容受支持 Ubuntu 目标的声明式配置工具：写一份 `.dbf.hcl`，先看
`plan`，再执行 `apply`，最后用 `check` 检查漂移。

> 管理 Alpine Linux？请查看姊妹项目 [AlpineForm](https://github.com/mofelee/alpineform)。

它把常见服务器配置变成可读、可审计、可重复的 HCL：

- 管理文件、目录、用户、组、APT、kernel/sysctl、systemd、nftables、Docker 和 Compose。
- 默认先生成变更计划，不先碰目标机。
- 在线模式通过 SSH 读取目标主机事实、远端 state 和实际状态。
- 每台 host 有独立远端 state 和 lock，避免并发 apply 打架。
- secret 和 sensitive 内容在 plan、state、HTML/JSON 输出中脱敏。
- `.dbf.hcl` 足够直接，适合人读，也适合 LLM 生成和修改。

当前项目仍处于 public preview / beta 阶段。Debian 13 amd64 是最高优先级目标，Debian 12
amd64 也进入 Beta 支持；Ubuntu 24.04 和 26.04 LTS amd64 是分别门禁的 Preview 目标。建议先在
低风险测试主机上试用。CLI、配置格式、state 和 plan JSON 在 stable 前仍可能调整。

<p align="center">
  <img src="./docs/demo/debianform-quickstart.svg" alt="DebianForm quickstart terminal demo" width="820">
</p>

## 30 秒安装

macOS 或 Linux 上推荐 Homebrew：

```bash
brew install mofelee/debianform/dbf
dbf version
```

也可以使用安装脚本：

```bash
curl -fsSL https://raw.githubusercontent.com/mofelee/debianform/main/scripts/install.sh | sh
dbf version
```

## 5 分钟快速开始

准备一台低风险 Debian 13 amd64 主机，并在控制机的 `~/.ssh/config` 里给它一个稳定名字。
DebianForm 默认把 `host "server1"` 当作 `ssh server1` 使用；连接细节交给 SSH config。

这里必须使用 root：DebianForm 需要安装包、写 `/etc`、管理 systemd，并在
`/var/lib/debianform` 和 `/var/lock/debianform` 写 state/lock。当前不支持 sudo、become
或非 root 管理连接。

```sshconfig
Host server1
  HostName 192.0.2.10
  User root
  IdentityFile ~/.ssh/id_ed25519
```

先确认普通 SSH 可以工作：

```bash
ssh server1 'cat /etc/debian_version && uname -m'
```

创建一个配置目录并进入目录。这个目录里先只放一份 `site.dbf.hcl`：

```bash
mkdir debianform-demo
cd debianform-demo
```

新建 `site.dbf.hcl`：

```hcl
variable "ss_password" {
  type      = string
  sensitive = true
}

component "shadowsocks_rust" {
  type    = "binary"
  version = "1.24.0"

  source "amd64" {
    url    = "https://github.com/shadowsocks/shadowsocks-rust/releases/download/v1.24.0/shadowsocks-v1.24.0.x86_64-unknown-linux-gnu.tar.xz"
    sha256 = "5f528efb4e51e732352f5c69538dcc76e8cf8f6d1a240dfb5b748a67f0b05f65"
  }

  extract {
    include = "ssserver"
  }

  install {
    path = "/usr/local/bin/ssserver"
  }

  directories {
    directory "/etc/shadowsocks-rust" {}
  }

  files {
    file "/etc/shadowsocks-rust/server.json" {
      mode = "0600"
      content = jsonencode({
        server      = "0.0.0.0"
        server_port = 8388
        password    = var.ss_password
        method      = "chacha20-ietf-poly1305"
        mode        = "tcp_and_udp"
      })
    }
  }

  systemd {
    service_unit "shadowsocks-rust" {
      description = "Shadowsocks Rust Server"
      run = [
        "/usr/local/bin/ssserver",
        "-c",
        "/etc/shadowsocks-rust/server.json",
      ]
      restart = "always"
      after   = ["network-online.target"]
      wants   = ["network-online.target"]
    }
  }

  services {
    service "shadowsocks-rust" {
      enabled = true
      state   = "running"
    }
  }
}

host "server1" {
  platform {
    architecture = "amd64"
    codename     = "trixie"
  }

  components = [
    component.shadowsocks_rust,
  ]
}
```

先在 shell 中传入真实密码，不写入配置文件。然后执行。因为当前目录只有这一份
`*.dbf.hcl`，所以不需要写 `-f`：

```bash
export DBF_VAR_ss_password="$(openssl rand -base64 32)"
dbf validate
dbf plan --offline
dbf plan
dbf apply
dbf plan
dbf check
```

这条路径覆盖了完整闭环：

- `validate`：本地解析和校验配置，不连接主机。
- `plan --offline`：本地预览资源地址和变更形状。
- `plan`：通过 SSH 读取目标主机事实、远端 state 和 observed 状态。
- `apply`：打印在线 preview，获取远端 lock 后重算并展示实际计划，获准后按资源图执行并写 state。
- 第二次 `plan`：预期 no-op。
- `check`：检查远端是否漂移；不一致时返回非零。

更完整的 Debian 新手教程见 [Quickstart](docs/quickstart.zh.md)；Ubuntu Preview 请按目标版本从
[24.04 Quickstart](docs/ubuntu-24.04-quickstart.zh.md)或
[26.04 Quickstart](docs/ubuntu-26.04-quickstart.zh.md)开始。后续章节见
[用户手册](docs/user-manual/README.zh.md)。完整多架构、低权限版本见
[`examples/shadowsocks-rust.dbf.hcl`](examples/shadowsocks-rust.dbf.hcl)。

## 常用命令

```bash
# 校验配置
dbf validate

# 本地预览，不连接目标机
dbf plan --offline

# 在线 plan，读取 facts/state/observed 状态
dbf plan

# 输出机器可读 plan
dbf plan --format json

# 输出静态 HTML plan
dbf plan --html plan.html

# 应用变更
dbf apply

# CI 或临时环境跳过确认
dbf apply --auto-approve

# 检查漂移
dbf check

# 格式化配置
dbf fmt

# 查看 component/variable 公开输入
dbf component inspect component_name
dbf variable inspect

# 为 Claude Code 安装 agent skill
mkdir -p ~/.claude/skills/debianform
dbf skill > ~/.claude/skills/debianform/SKILL.md
```

不加 `-f` 时，`dbf` 会读取当前工作目录，也就是你运行命令的这个目录下所有
`*.dbf.hcl` 文件，并按文件名排序。传入一个或多个 `-f path` 时，`path` 可以是文件或目录；
文件按命令行顺序读取，目录会展开为该目录直属的 `*.dbf.hcl` 文件并按文件名排序，不递归读取子目录。

例如：

```bash
dbf validate -f ../shared -f .
dbf plan -f ../shared/base.dbf.hcl -f ./hosts/prod.dbf.hcl --offline
```

默认情况下，`host "<name>"` 会通过 `ssh <name>` 连接，管理用户为 root。推荐把
`HostName`、`User`、`IdentityFile`、`ProxyJump`、端口等连接细节放在 `~/.ssh/config`。
只有需要覆盖默认连接名、端口、identity file 或 state 路径时，才在 `.dbf.hcl` 中写
`ssh` 或 `state` block。

## 配置模型

DebianForm 的用户层只写 `host`、`profile`、`component`、`locals`、`variable` 和领域块。
不需要写低阶 provider 资源。

这几个顶层概念的边界是：

<p align="center">
  <img src="./docs/host-profile-component-model.svg" alt="DebianForm host、profile 和 component 配置模型" width="1080">
</p>

- `host` 是最终执行单元。`plan`、`apply`、`check` 都以 host 为目标；每台 host 有自己的
  SSH 连接、远端 state 和 lock。
- `profile` 是不可传参的基础配置片段，用来沉淀可复用的主机配置。profile 可以被
  profile 或 host import；被 import 的内容先合并，当前 profile/host 后合并并覆盖
  同名字段。profile 也可以挂载 component。
- `component` 是可传参的复用部署单元，用来封装一组资源、公开 typed input，并可选择
  声明 artifact 下载、构建和安装。component 只有被 host 直接或通过 profile 挂载后才会展开；它没有 host
  的完整语义，也不会独立执行。
- `script` / `on_change` 是 component 的内部运行生命周期：component 可以声明文件变更后
  需要执行的 reload/restart/activate 脚本，host 只负责挂载 component 和传入 input。

一份 `.dbf.hcl` 可以把复用、主机事实、包、文件、systemd、服务和断言放在同一个
声明式模型里。下面是常用语法速查；完整可运行版见
[`examples/fleet.dbf.hcl`](examples/fleet.dbf.hcl)。

```hcl
locals {
  admin_key = "ssh-ed25519 AAAA... admin@example"
}

variable "environment" {
  type     = string
  default  = "staging"
  nullable = false

  validation {
    condition     = contains(["dev", "staging", "prod"], var.environment)
    error_message = "environment must be dev, staging, or prod."
  }
}

profile "base" {
  system {
    timezone = "UTC"
    locale   = "en_US.UTF-8"
  }

  packages {
    install = ["ca-certificates", "curl", "vim"]
  }

  groups {
    group "deploy" {}
  }
}

component "app" {
  input "listen_addr" {
    type    = string
    default = "127.0.0.1:8080"
  }

  groups {
    group "app" {
      system = true
    }
  }

  users {
    user "app" {
      system = true
      group  = "app"
    }
  }

  systemd {
    service_unit "app" {
      description = "App worker"
      run         = ["/usr/local/bin/app", "--listen", input.listen_addr]
      user        = "app"
      group       = "app"
      restart     = "always"

      service_config = {
        NoNewPrivileges = true
        ProtectSystem   = "strict"
      }
    }
  }

  services {
    service "app" {
      enabled = true
      state   = "running"
    }
  }
}

host "app1" {
  imports = [profile.base]

  component "app" {
    source = component.app
    inputs = {
      listen_addr = "127.0.0.1:8080"
    }
  }

  system {
    hostname = "app1"
  }

  platform {
    codename = "trixie"
  }

  files {
    file "/etc/app/config.env" {
      owner   = "root"
      group   = "app"
      mode    = "0640"
      content = "APP_ENV=${var.environment}\n"
    }
  }

  systemd {
    resolved {
      enable = true

      resolve = {
        DNS = ["1.1.1.1", "9.9.9.9"]
      }
    }

    timer "app-healthcheck" {
      enable = true
      state  = "running"

      timer = {
        Unit       = "app.service"
        OnCalendar = "hourly"
        Persistent = true
      }
    }
  }

  assert {
    condition = self.platform.codename == "trixie"
    message   = "app1 example expects Debian 13 trixie."
  }
}
```

更多可运行样例在 `examples/`。
常用本地预览命令：

```bash
dbf validate -f examples/bbr.dbf.hcl
dbf plan -f examples/bbr.dbf.hcl --offline
dbf validate -f examples/debian12-amd64.dbf.hcl
dbf plan -f examples/debian12-amd64.dbf.hcl --offline
dbf validate -f examples/ubuntu-24.04-preview.dbf.hcl
dbf plan -f examples/ubuntu-24.04-preview.dbf.hcl --offline
dbf validate -f examples/ubuntu-26.04-preview.dbf.hcl
dbf plan -f examples/ubuntu-26.04-preview.dbf.hcl --offline
dbf validate -f examples/bird-wireguard-networkd.dbf.hcl
dbf plan -f examples/bird-wireguard-networkd.dbf.hcl --offline
dbf validate -f examples/shadowsocks-rust.dbf.hcl
dbf validate -f examples/realistic-systemd-app.dbf.hcl
dbf plan -f examples/realistic-systemd-app.dbf.hcl --offline
dbf validate -f examples/fleet.dbf.hcl
dbf plan -f examples/fleet.dbf.hcl --offline
dbf plan -f examples/nftables.dbf.hcl --offline
```

Docker 官方源和跨架构 component 依赖目标 platform facts。真实主机上使用在线
`dbf plan`；Ubuntu 纯离线预览必须声明完整的 `platform.distribution`、`platform.version`、
`platform.architecture` 和 `platform.codename`。

当前 README 覆盖的可运行示例：

- `examples/bbr.dbf.hcl`
- `examples/apt-repository.dbf.hcl`
- `examples/bird2.dbf.hcl`
- `examples/bird-wireguard-networkd.dbf.hcl`
- `examples/component-binary.dbf.hcl`
- `examples/component-for-each.dbf.hcl`
- `examples/debian12-amd64.dbf.hcl`
- `examples/docker-minimal.dbf.hcl`
- `examples/docker-official-mirror.dbf.hcl`
- `examples/expression-functions.dbf.hcl`
- `examples/files-plan-preview.dbf.hcl`
- `examples/fleet.dbf.hcl`
- `examples/mihomo.dbf.hcl`
- `examples/nftables.dbf.hcl`
- `examples/plan-preview.dbf.hcl`
- `examples/profile-components.dbf.hcl`
- `examples/profile-merge.dbf.hcl`
- `examples/realistic-systemd-app.dbf.hcl`
- `examples/shadowsocks-rust.dbf.hcl`
- `examples/systemd-service.dbf.hcl`
- `examples/ubuntu-24.04-preview.dbf.hcl`
- `examples/ubuntu-26.04-preview.dbf.hcl`
- `examples/user-group.dbf.hcl`
- `examples/variable-secret-file.dbf.hcl`

更完整的示例状态和覆盖范围见 [支持矩阵](docs/support-matrix.zh.md)。

## 支持边界

- CLI 可运行在 Linux 和 macOS 的 amd64/arm64。
- 被管理目标主机当前最高优先级是 Debian 13 amd64。
- Debian 12 amd64 为 Beta，和 Debian 13 amd64 一起进入阻断式 libvirt CI；Debian 12 arm64
  仍为 Preview。
- Ubuntu 24.04 和 26.04 LTS amd64 均为 Preview，并各有独立的 25-case 阻断矩阵和 gate；
  其他 Ubuntu 版本、Ubuntu arm64 和桌面环境为 Unsupported。
- DebianForm 不管理 Netplan 或 NetworkManager；Ubuntu 上的 networkd 配置需要运维人员先准备
  native-networkd 目标，普通非网络资源不受此限制。
- Debian 11 及更早版本为 Unsupported。
- 在线 `plan`、`apply`、`check` 当前要求目标主机可用 root SSH key 登录。
- `ssh.user` 只能省略或设置为 `"root"`；不支持 sudo、become 或非 root 管理连接。
- 服务进程仍可以通过 systemd `user`/`group` 以低权限运行；这不改变管理连接必须是 root。

平台细节见 [支持矩阵](docs/support-matrix.zh.md) 和
[平台支持策略](docs/platform-support-strategy.zh.md)。安全边界见
[安全模型](docs/security-model.zh.md)。

## 文档索引

- [Quickstart](docs/quickstart.zh.md)：Debian 上从零到第一次 `apply/check`。
- [Ubuntu 24.04 Preview Quickstart](docs/ubuntu-24.04-quickstart.zh.md)：Ubuntu 24.04 LTS amd64 的安全首跑路径。
- [Ubuntu 26.04 Preview Quickstart](docs/ubuntu-26.04-quickstart.zh.md)：Ubuntu 26.04 LTS amd64 与 `resolute` 完整 tuple 的安全首跑路径。
- [用户手册](docs/user-manual/README.zh.md)：由浅入深的可运行教程。
- [CLI 手册](docs/cli.zh.md)：所有命令、参数、输出和限制。
- [真实部署模板](docs/realistic-deployment-example.zh.md)：低权限 systemd app 模板。
- [Operations Runbook](docs/operations-runbook.zh.md)：state lock、失败恢复、drift 排查。
- [支持矩阵](docs/support-matrix.zh.md)：当前支持的系统、领域块、示例和验证覆盖。
- [兼容性政策](docs/compatibility-policy.zh.md)：beta/stable 的兼容和迁移规则。
- [Plan JSON 格式](docs/plan-format.zh.md)：`dbf plan --format json` 的结构化输出。
- [State 格式](docs/state.zh.md)：远端 state、lock、ownership 和脱敏规则。
- [Docs 索引](docs/README.zh.md)：所有用户文档、维护文档和归档设计稿入口。

## 发布产物校验

每个 GitHub Release 包含平台 tarball、`checksums.txt`、cosign keyless bundle、SBOM
和 GitHub provenance attestation。快速校验 checksum：

```bash
sha256sum --check checksums.txt
```

完整发布和校验流程见 [release process](docs/release-process.zh.md)。

## 开发

```bash
make build
make test
```

libvirt 集成测试位于 `test/integration/libvirt/`，用于在全新的 Debian VM 中验证
`validate`、`apply`、`check` 闭环。
