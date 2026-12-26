<p align="right">
  <a href="support-matrix.md">English</a> | <strong>简体中文</strong>
</p>

# DebianForm 支持矩阵

本文档把 DebianForm 当前可承诺的 CLI 平台、目标主机、配置 block、domain/resource 类型和
验证覆盖放在一处。项目仍处于 public preview / beta 阶段；这里的“支持”表示当前仓库中存在实现、
文档和自动化验证入口，不等同于 stable/GA 兼容性承诺。
每个已实现 DSL 指令的字段、默认值、限制和可测试示例见
[DSL reference](dsl-reference.zh.md)。
DSL、CLI、state schema 和 plan JSON 的具体兼容规则见
[compatibility policy](compatibility-policy.zh.md)。
root-only SSH、权限边界、secret 处理和漏洞响应见
[security model](security-model.zh.md)。
目标发行版、版本和架构进入 Beta/Preview 的条件见
[platform support strategy](platform-support-strategy.zh.md)。
Linux Homebrew best-effort 规则见
[Linux Homebrew verification policy](linux-homebrew-verification-policy.zh.md)。

## 状态定义

| 状态 | 含义 |
| --- | --- |
| Beta | 当前主路径，已有实现、测试或集成用例；stable 前仍可能发生破坏性变更。 |
| Preview | 已实现但验证覆盖或用户反馈较少；真实生产使用前需要额外小范围验证。 |
| Compat | 为兼容旧配置保留；新配置不推荐继续扩展。 |
| Design-only | 文档或 fixture 表达方向，当前不作为可运行能力承诺。 |
| Unsupported | 当前版本明确不支持。 |

## CLI 和目标主机

| 项目 | 当前状态 | 说明 |
| --- | --- | --- |
| CLI on Linux amd64 | Beta | release tarball、curl installer 和本地/CI 检查覆盖；Homebrew install/test/upgrade 当前 best-effort。 |
| CLI on Linux arm64 | Preview | release artifact 已构建；真实 arm64 curl installer 仍需人工或 runner 验证。 |
| CLI on macOS amd64 | Beta | release artifact、curl installer 和 Homebrew install/test/upgrade 已验证。 |
| CLI on macOS arm64 | Beta | release artifact、curl installer 和 Homebrew install/test/upgrade 已验证。 |
| Target Debian 13 amd64 | Beta | 最高优先级目标；25 个 libvirt cases 全部作为阻断门禁。 |
| Target Debian 13 arm64 | Preview | runtime facts 和架构选择支持 arm64，但缺少真实 arm64 目标主机矩阵。 |
| Target Debian 12 amd64 | Beta | 25 个 libvirt cases 与 Debian 13 使用同一阻断门禁。 |
| Target Debian 12 arm64 | Preview | runtime facts 可识别 arm64，但缺少 Debian 12 arm64 apply/check 矩阵。 |
| Target Debian 11 或更早版本 | Unsupported | 不进入当前版本支持承诺或 release gate。 |
| Debian testing/unstable | Unsupported | 不进入当前 beta 支持承诺。 |
| Target Ubuntu 24.04 LTS amd64 | Preview | 独立 25-case 阻断矩阵；范围和排除项见 Ubuntu 支持契约。 |
| Target Ubuntu 26.04 LTS amd64 | Preview | 官方 released image、独立 25-case 阻断矩阵和独立 gate；只允许 `resolute` amd64 Server。 |
| Ubuntu 22.04、其他 Ubuntu 版本、Ubuntu arm64 或桌面 | Unsupported | 不进入当前版本支持承诺或 release gate。 |
| 其他发行版 | Unsupported | 未进入被管理目标 allowlist。 |
| root SSH 管理连接 | Beta | `ssh.user` 只能省略或为 `"root"`。 |
| sudo/become/非 root 管理连接 | Unsupported | 当前不支持 sudo 提权、become 或非 root 管理连接。 |

CI 当前自动发现 25 个 libvirt cases，并展开为 Debian 12、Debian 13、Ubuntu 24.04 和
Ubuntu 26.04 四套 amd64 矩阵，共 100 个阻断 libvirt jobs。两个 Ubuntu 版本分别使用
`Ubuntu 24.04 target matrix gate` 和 `Ubuntu 26.04 target matrix gate`；Debian 12/13 使用
`Managed target matrix gate`。Debian 13 仍是本地默认值和新功能的最高优先级目标。

加入 `component-moved` case 之前最后一次完整四目标门禁基线是提交
[`0211ab2c98d674182dc91a9af7bd887dc91e5539`](https://github.com/mofelee/debianform/commit/0211ab2c98d674182dc91a9af7bd887dc91e5539)：
[CI run 29418825778](https://github.com/mofelee/debianform/actions/runs/29418825778) 中 Debian 12、
Debian 13、Ubuntu 24.04 和 Ubuntu 26.04 amd64 分别通过 `20/20` 个 libvirt cases，三个
aggregate gates 均成功；连同 unit job 共 `84/84`。Ubuntu 26.04 使用官方 released image
`ubuntu-26.04-server-cloudimg-amd64.img`，SHA-256 为
`0826c5005ebc70edcfc4519e5d65eca766782f16426231c4c3e92b811ba8df0b`。

host-scoped shared script 新增的 `shared-script-networkd` case 已于 2026-07-12 在真实 Debian 13
amd64 VM 上通过 14 个断言，覆盖双文件一次 reload、no-op 零 reload、单文件 drift 一次 reload、
raw policy route/rule 生效和清理。上述 CI run 和三个 gates 保留了此前的 20-case 基线；
当前 25-case gate 还要求 `component-moved`、`bird-wireguard-networkd`、
`resource-dependencies`、`component-multi-instance-names` 和 `component-artifact-dependency`
在每个目标上通过。

## CLI 命令

| 命令 | 当前状态 | 验证范围 |
| --- | --- | --- |
| `dbf validate` | Beta | parser、merge、HostSpec、runnable examples 和 CLI 单测覆盖。 |
| `dbf plan` | Beta | offline/online plan、text/json/html renderer、debug provider address 覆盖。 |
| `dbf apply` | Beta | state lock、apply state 写入、DAG 调度和 libvirt integration cases 覆盖。 |
| `dbf check` | Beta | 在线 drift 检测和非零退出路径覆盖。 |
| `dbf fmt` | Beta | HCL formatter 原地格式化。 |
| `dbf component inspect` | Beta | component input API JSON 输出覆盖。 |
| `dbf variable inspect` | Beta | variable API JSON 输出覆盖。 |
| `dbf version` / `--version` | Beta | release metadata 和 CLI 单测覆盖。 |
| `dbf skill` | Beta | 内嵌 agent skill；输出和 HCL 示例由 CLI 单测覆盖。 |

## 顶层配置 Block

| Block | 当前状态 | 说明 |
| --- | --- | --- |
| `variable` | Beta | 支持 type/default/description/nullable/sensitive/ephemeral/deprecated/validation；`const` 当前作为 metadata 输出。 |
| `locals` | Beta | 支持本地表达式和值复用。 |
| `profile` | Beta | 支持 imports、domain block、component 挂载和 assert；用于 host 配置复用。 |
| `component` | Beta | 支持 binary/file/archive/ca_certificate/source artifact，以及 typed input 和 validation。 |
| `host` | Beta | 当前主入口；承载 SSH、state、system 和各领域 block。 |

## Host Domain Blocks

| Domain/block | 当前状态 | 主要能力 | 主要验证 |
| --- | --- | --- | --- |
| `ssh` | Beta | root SSH host/port/user/identity_file。 | CLI online plan/apply/check。 |
| `state` | Beta | 每 host state path、lock path、atomic write、stale lock 接管。 | state、engine、SSH backend 单测。 |
| `system` | Beta | desired hostname、timezone 和默认 locale；省略字段不管理远端值。 | merge/graph/engine 单测，`hostname` 和 `system-settings` integration cases。 |
| `platform` | Beta | 目标 distribution/version/architecture/codename facts，用于目标校验、Docker 官方源、component source selection 和离线 plan。 | merge/graph/plan 单测和四套 target integration matrices。 |
| `kernel` | Beta | kernel module、sysctl 持久化和运行时应用。 | BBR example 和 libvirt `bbr` case。 |
| `packages` | Beta | package install，含 repository/显式 resource dependency 和确定性 dpkg conffile 策略。 | graph/plan/provider 测试和 `resource-dependencies` integration。 |
| `apt` | Beta | deb822 repository、source file、signing key、APT refresh operation。 | `apt-source` integration case。 |
| `files` | Beta | content/source、write-only content_version、sensitive redaction、ownership/mode。 | files integration、secret redaction matrix。 |
| `secrets` | Compat | `secrets.file` 作为旧写法兼容层。 | deprecation warning、secret redaction tests。 |
| `directories` | Beta | directory ownership/mode/ensure。 | graph/engine coverage。 |
| `groups` | Beta | group gid/system/ensure。 | user/group example 和 tests。 |
| `users` | Beta | uid/home/shell/primary group/supplementary groups/authorized keys。 | user/group example 和 tests。 |
| `systemd.unit` | Beta | 原始 unit 文件管理。 | systemd examples 和 integration case。 |
| `systemd.service_unit` | Beta | raw/structured `.service` 生成，并可在 unit 变化后执行 restart/reload/try-restart。 | graph/engine 重试测试和 `systemd-service-unit` integration case。 |
| `systemd.timer` | Preview | 结构化 `.timer` 生成，并可管理 timer enabled/state。 | merge/graph 单测、`fleet` 示例和 `systemd-extensions` integration case。 |
| `systemd.resolved` | Preview | 管理 `/etc/systemd/resolved.conf.d/debianform.conf` drop-in，并可管理/重启 `systemd-resolved`。 | merge/graph 单测、`fleet` 示例和 `systemd-extensions` integration case。 |
| `systemd.journald` | Preview | 管理 `/etc/systemd/journald.conf.d/debianform.conf` drop-in，并可重载/重启 journald。 | merge/graph 单测、`fleet` 示例和 `systemd-extensions` integration case。 |
| `systemd.networkd` | Preview | 兼容语法、任意重复通用 section、raw content/source、WireGuard peer、shared reload、需显式启用的链路重建、interface reconfigure、按 declaration identity 的 post-reload hook 和 networkd enable。Ubuntu 仍仅限通过只读 active-Netplan preflight 的 operator-prepared native-networkd。 | generic/raw parser、graph、plan、redaction、lifecycle 测试；BIRD/WireGuard 示例；networkd integration cases。 |
| `services` | Beta | systemd service enabled/state，支持 running/stopped/restarted/reloaded。 | service tests 和 integration cases。 |
| `nftables` | Beta | `/etc/nftables.conf`、snippet file、validate/activate。 | `nftables` integration case。 |
| `docker` | Beta | Docker Engine、daemon、users、Compose project。 | Docker graph/plan/apply tests 和 integration cases。 |
| `assert` | Beta | host/profile 合并后断言，失败阻止 validate/plan/apply。 | parser/merge 单测。 |

## Resource / Provider 类型

| 类型 | 当前状态 | 来源 DSL | 说明 |
| --- | --- | --- | --- |
| `system_hostname` | Beta | `system.hostname` | 显式声明时管理系统 hostname；移除配置后只 forget state，不重置远端。 |
| `system_timezone` | Beta | `system.timezone` | 显式声明时管理系统 timezone；移除配置后只 forget state，不重置远端。 |
| `system_locale` | Beta | `system.locale` | 显式声明时管理系统默认 `LANG`，按需生成 glibc locale，并保留未管理的 `LC_*`。 |
| `kernel_module` | Beta | `kernel.modules` | 加载并持久化 kernel module。 |
| `sysctl` | Beta | `kernel.sysctl` | 写 sysctl 配置并应用运行时值。 |
| `package` | Beta | `packages`、`docker.package` | APT package 安装。 |
| `apt_signing_key` | Beta | `apt.repository.signing_key`、Docker official repo | 管理 keyring 文件。 |
| `file` | Beta | `apt.source_file`、`files.file`、Docker daemon/Compose、systemd drop-in | 管理普通文件和敏感摘要。 |
| `directory` | Beta | `directories.directory`、Docker Compose | 管理目录。 |
| `group` | Beta | `groups.group`、`docker.users` | 管理 group。 |
| `user` | Beta | `users.user` | 管理 user。 |
| `user_group_membership` | Beta | `docker.users` | 将已有或声明用户加入 supplementary group。 |
| `systemd_unit` | Beta | `systemd.unit`、`systemd.service_unit`、`systemd.timer`、Docker Compose | 管理 systemd unit 文件。 |
| `service` | Beta | `services.service`、systemd timer/resolved/journald、Docker service/Compose service | 管理 systemd enabled/state。 |
| `nftables_file` | Beta | `nftables.file` | 管理 nftables 文件并触发 validate/activate。 |
| `networkd_netdev` | Preview | `systemd.networkd.netdev` | 管理 structured/raw `.netdev` 文件、shared activation 和删除时的 runtime link cleanup。 |
| `networkd_network` | Preview | `systemd.networkd.network` | 管理 structured/raw `.network` 文件及 shared reload/reconfigure/post-reload activation。 |
| `component_artifact` | Beta | `component.source` | 下载或准备 binary/file/archive/ca_certificate/source artifact。 |
| `docker_package_conflicts` | Beta | `docker.package.source = "official"` | 检测并按策略移除冲突包。 |
| `docker_compose_project` | Beta | `docker.compose` | 收敛 Compose project running/stopped/absent。 |
| `operation` | Beta | graph operations | APT refresh、systemd daemon-reload、service restart、Compose config 等命令型步骤。 |

## Docker DSL

| 能力 | 当前状态 | 说明 |
| --- | --- | --- |
| `docker { enable = true }` | Beta | 默认使用 Docker 官方 APT 源和官方 packages。 |
| `package.source = "official"` | Beta | 默认值；按已验证 distribution 选择 Docker Debian/Ubuntu 官方 APT 源，安装 `docker-ce`、CLI、containerd、buildx、compose plugin。 |
| `package.repository_url` / `package.gpg_url` | Beta | official source 下覆盖当前发行版的 Docker official APT repo/key URL；自定义 URL 不做跨发行版改写。 |
| `package.source = "none"` | Beta | 不安装 Docker package，但仍可管理 daemon/service/Compose。 |
| `package.source = "custom"` | Beta | 用户自行声明 repo/key/package；Docker block 不生成 package 节点。 |
| `package.channel = "stable"` | Beta | 当前唯一实现 channel。 |
| `package.version` | Unsupported | 版本 pinning 尚未实现。 |
| `remove_conflicts = "auto"/true/false` | Beta | official source 下检测 Docker 冲突包。 |
| `daemon.settings` | Beta | 生成 `/etc/docker/daemon.json`，变化后 restart Docker。 |
| `docker.users` | Beta | 创建/复用 `docker` group，并添加 supplementary membership。 |
| `compose "<name>"` | Beta | 管理 Compose project、文件、env file、systemd unit/service。 |
| 多个 `compose file` block | Unsupported | 当前每个 Compose project 只支持一个主 `file` block。 |
| 多个 `env_file` block | Beta | 支持按 label 管理多个 env file。 |
| HCL 自动生成 Compose YAML | Design-only | 后续语法糖，不属于当前主路径。 |
| Registry login / rootless Docker / Swarm / Kubernetes / Podman backend | Unsupported | 不属于当前 MVP。 |

## Component 和变量

| 能力 | 当前状态 | 说明 |
| --- | --- | --- |
| Component artifact `binary` | Beta | 架构选择、URL sha256、install path。 |
| Component artifact `file` | Beta | 下载或读取本地文件并安装。 |
| Component artifact `archive` | Beta | extract/build/install 路径。 |
| Component artifact `ca_certificate` | Beta | 安装 CA 并触发 `update-ca-certificates`。 |
| Component artifact `source` | Beta | source build workflow。 |
| Component input type system | Beta | primitive、list/map/set/object/tuple/optional。 |
| Component input validation | Beta | 当前 input 自校验和受限函数集合。 |
| Component script/on_change | Beta | component 内文件变更触发 script，支持 `once` / `each` 和触发上下文环境变量。 |
| Host-scoped shared script/on_change | Beta | 根 script 按声明身份和 host 聚合多个 component 文件触发；仅支持 `once`。 |
| Sensitive input propagation | Beta | 派生 file/unit content 在 plan/state 中脱敏。 |
| Top-level variable | Beta | CLI var、var file、auto var file、env var、validation。 |
| Ephemeral variable | Beta | 不写入 state；结构性字段限制。 |
| `secrets.file` | Compat | 继续可用但会 warning；新配置优先 `variable + files.file`。 |

## 示例和集成验证

| 示例或 case | 当前状态 | 覆盖内容 |
| --- | --- | --- |
| `examples/bbr.dbf.hcl` | Beta | kernel module、sysctl、assert。 |
| `examples/apt-source-file.dbf.hcl` | Beta | APT source file。 |
| `examples/apt-repository.dbf.hcl` | Beta | APT repository 和 signing key。 |
| `examples/bird2.dbf.hcl` | Beta | component 展开和 service/file/package。 |
| `examples/bird-wireguard-networkd.dbf.hcl` | Preview | 可 offline 运行的 BIRD-owned routing 示例，含 dummy loopback、两个 WireGuard link、重复 Address/Route/Peer section、reconfigure 和一个 post-reload export script。 |
| `examples/component-binary.dbf.hcl` | Beta | binary artifact，真实 apply 前需替换 sha256。 |
| `examples/component-for-each.dbf.hcl` | Beta | 用 `for_each` 按 map 的每个键挂载 component，并用 `moved` 迁移已有挂载。 |
| `examples/component-source-build.dbf.hcl` | Beta | source build component。 |
| `examples/component-inputs.dbf.hcl` | Beta | typed input、validation、sensitive。 |
| `examples/expression-functions.dbf.hcl` | Beta | 在 locals、networkd 字段和 component input 中使用集合、字符串和 CIDR 函数。 |
| `examples/profile-components.dbf.hcl` | Beta | 在 profile 中挂载 component，并在 host 上覆盖 input、替换或移除挂载。 |
| `examples/component-script-on-change.dbf.hcl` | Beta | component 内 `files.file.on_change` 触发 script operation。 |
| `examples/shared-networkd-reload.dbf.hcl` | Beta | 两个 component 的 raw networkd 文件共享一个 host-scoped reload script。 |
| `examples/debian12-amd64.dbf.hcl` | Beta | Bookworm amd64 platform assertion 和 `plan --offline` smoke。 |
| `examples/ubuntu-24.04-preview.dbf.hcl` | Preview | Ubuntu 24.04 noble amd64 四元组、普通 file apply/no-op/check；不声明网络资源。 |
| `examples/ubuntu-26.04-preview.dbf.hcl` | Preview | Ubuntu 26.04 resolute amd64 四元组、普通 file apply/no-op/check；不声明网络资源。 |
| `examples/docker-*.dbf.hcl` | Beta | Docker minimal、official mirror、daemon、Compose 和 users。 |
| `examples/fleet.dbf.hcl` | Preview | 当前语法速查，覆盖 profile/component/host、systemd timer/resolved/journald、Docker、nftables 等组合用法。 |
| `examples/nftables.dbf.hcl` | Beta | nftables validate/activate。 |
| `examples/realistic-systemd-app.dbf.hcl` | Beta | 低权限 systemd app 部署模板，覆盖 user/group、目录、文件、unit 和 service。 |
| `examples/shadowsocks-rust.dbf.hcl` | Beta | shadowsocks-rust binary component、配置文件和 systemd service。 |
| `examples/systemd-service*.dbf.hcl` | Beta | raw unit 和 structured service_unit。 |
| `examples/user-group.dbf.hcl` | Beta | users/groups/directories/files。 |
| `examples/variable-secret-file.dbf.hcl` | Beta | variable + sensitive file 写入。 |
| `examples/wireguard-networkd.dbf.hcl` | Preview | WireGuard networkd component，多 peer 和多 interface 复用，需准备本地 secrets。 |
| `test/integration/libvirt/cases/bird-wireguard-networkd` | Preview | BIRD-owned dummy/WireGuard topology、reviewed networkd 输出、activation 去重、drift 修复、runtime 删除和脱敏；WireGuard 链路重建，含运行时 MTU 和 endpoint 检查、超时和重试。 |
| `test/integration/libvirt/cases/systemd-extensions` | Preview | `service_config`、timer enable/state 和实际触发、resolved/journald drop-in、漂移修复和删除。 |
| `test/integration/libvirt/cases/script-on-change` | Beta | component file 变更触发 script、no-op 不重复触发、配置更新再次触发。 |
| `test/integration/libvirt/cases/component-moved` | Beta | component-prefix state 迁移、一个真实文件 update/operation、保留及移除 block 后收敛和清理。 |
| `test/integration/libvirt/cases/component-multi-instance-names` | Beta | 同一 component 挂载两次，每个实例使用独立的 systemd unit、service、目录和文件名称；迁移到 `for_each` 且无远端变更、移除一个键、no-op 收敛和清理。 |
| `test/integration/libvirt/cases/resource-dependencies` | Beta | package 到 managed conffile 到 service 排序、no-op 收敛、keep-policy upgrade、反向删除和清理。 |
| `test/integration/libvirt/cases/*` | Beta/Preview | Debian 12/13 amd64 各 25 个 Beta cases，Ubuntu 24.04/26.04 amd64 各 25 个 Preview cases；覆盖 platform assertion、validate、online plan、drift check、apply、JSON no-op plan、check 和 case-specific assertions。 |

## 当前不支持或尚未承诺

- 真实 beta 用户反馈仍在收集中；反馈入口和 triage 流程见
  [beta feedback and triage](beta-feedback-triage.zh.md)。
- Stable/GA 级别兼容性政策已经成文；仍需多个 release 验证执行效果。
- `.deb` 包和 apt repository 发布渠道尚未实现；可行性评估见
  [apt repository feasibility](apt-repository-feasibility.zh.md)。
- sudo/become/非 root 管理连接。
- Ubuntu 22.04、Ubuntu arm64、桌面环境和其他未列出的 Ubuntu 版本或目标系统。
- Netplan、NetworkManager、cloud-init、Snap、PPA 和 Ubuntu Pro 生命周期管理。
- 完整私有 registry 生命周期管理。
- rootless Docker、Swarm、Kubernetes、Podman backend。
- 单个 Docker container/image/network/volume 的低阶资源 DSL。
- HCL 对象完整生成 Compose YAML。
