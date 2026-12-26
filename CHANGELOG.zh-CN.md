# 变更日志

<p align="right"><a href="CHANGELOG.md">English</a> | <strong>简体中文</strong></p>

DebianForm 的所有重要变更都会记录在此文件中。

公开 beta 版本线开始后，本项目遵循语义化版本控制。

## v0.13.0

- 新增 `dbf skill`，输出内嵌的 `SKILL.md`，用于向 AI coding agent 说明 DSL、CLI 工作流和安全规则。
- 既有配置不受影响。resource address 不变，state schema 仍为 version 2，plan JSON 仍为
  `debianform.plan.alpha1`，无需迁移。

## v0.12.0

- 如果已挂载 component 声明的 script 没有被任何资源通过 `files.file.on_change` 或 networkd
  `activation.post_reload` 引用，`validate`、`plan`、`check` 和 `apply` 现在会发出 warning，因为这样的
  script 永远不会执行。warning 写入 stderr，每个 script 声明只输出一次，不改变 plan 输出和退出码。
- component 挂载现在支持 `for_each`，可使用 map、object 或字符串 set。`inputs` 和 `staging_root` 可以使用
  `each.key` 和 `each.value`。instance 地址形如 `host.server1.components.link["a"]`，因此修改一个键不影响
  其他 instance。sensitive 或 ephemeral 键会报错；sensitive 值继续脱敏。`moved` 接受
  `component.link["a"]` 这样的带键 instance，已有挂载可以迁移而不产生远端变更。script 可通过新的
  `DBF_COMPONENT_KEY` 变量读取键。其他挂载的地址不变。
- 修复仅 component 名称变化时，`moved` 会产生多余的 update，并重启使用 `change_action` 的 service 的问题。
- 表达式新增集合、字符串和 CIDR 函数：`merge`、`concat`、`length`、`contains`、`keys`、`values`、
  `flatten`、`distinct`、`sort`、`join`、`split`、`format`、`replace`、`trimspace`、`cidrhost`、
  `cidrnetmask` 和 `cidrsubnet`。它们也可用于 `validation` condition 和 `templatefile()` 模板；模板现在还
  支持 `jsonencode` 和 `toset`。CIDR 函数支持 IPv4 和 IPv6。结果会保留 sensitive 和 ephemeral 标记。
  `validation` 中的 `length` 现在也接受 map、object 和字符串。
- 修复单独读取计算得到的 map 或 list 的元素时丢失 sensitive 和 ephemeral 标记的问题，例如
  `inputs = var.settings`。此前这些值可能出现在 plan 中。传给未声明 `sensitive` 的 component input 的
  sensitive 值，现在会在编译后的 host spec 中脱敏；sensitive map key 现在会报错，而不再导致崩溃。
- profile 现在可以用 `components = [...]` 和 `component "name" { ... }` 挂载 component，也支持嵌套
  import。host 或后面的 profile 可省略 `source` 来覆盖单个 input，用
  `source = force(component.name)` 替换挂载，用 `source = unset()` 移除挂载。同一 instance 的
  source 不同时会报错，并显示两处位置。resource address 不变，因此把未修改的挂载从 host 移到
  profile 不会产生 plan 变更。设为 `unset()` 的 input 现在使用 default；此前 nullable input 会变为 null。
- 为 `systemd.networkd` 的 netdev 新增 `activation.recreate`。netdev 内容变化时，apply 会删除列出的
  链路，只 reload 一次 networkd，并为每条链路最多等待 30 秒，然后执行 reconfigure operation 和
  `post_reload` script。它用于应用 networkd 不会在已有链路上更新的设置，例如 WireGuard 的 MTU 或
  peer endpoint。重建会中断流量，因此需要显式启用，并显示在 plan 中。只接受由该 netdev 创建的链路。
  activation 失败或超时会使 apply 失败，并由下一次 apply 继续。仅新增 `recreate` 不会产生变更。
- 修复仅 DebianForm 地址变化时资源被误删的问题。如果同一主机上仍有声明的资源管理同一个远端对象
  （路径、软件包、用户、用户组、service unit、authorized key 等），旧 state 记录现在会被转移，
  而不是销毁远端对象。覆盖组件之间、组件与主机之间的移动，以及从 `files.file` 迁移到原生
  `systemd.networkd`。ownership 保持不变；声明为 `ensure = "absent"` 的对象仍会被删除；
  `lifecycle.prevent_destroy` 只阻止真正会销毁对象的 plan。
- 修复仅 Compose 文件或 `env_file` 内容变化时，运行中的 Docker Compose project 不会收敛的问题。
  plan 现在会更新 project，apply 按配置的 `pull`、`recreate` 和 `remove_orphans` 选项执行
  `docker compose up -d`；`up` 失败后，下一次 apply 会重试。stopped 和 absent project 不会被启动。
  仅升级版本不会更新任何 project，但此前已错过内容变更的 project 需要手动执行一次
  `docker compose up -d`。
- 既有配置的 resource address 不变，state schema 仍为 version 2，plan JSON 仍为
  `debianform.plan.alpha1`，无需迁移 state。请按上文说明检查设为 `unset()` 的 input，以及此前已错过
  内容变更的 Compose project。

## v0.11.0

- 新增可配置的远端 component staging：host/profile 使用 `staging.root`，单个 instance 使用
  `staging_root`。既有配置保留临时目录默认值；archive install 在 destination 旁 staging，
  以便在同一文件系统提交；workspace 保持私有并在成功或失败后清理；失败时会报告所选路径和
  可用空间。
- 为带 label 的 package、managed file 和 service resource 新增 typed `depends_on` 排序，覆盖
  merge/component 展开后解析、带 source location 的校验、cycle 诊断、plan 输出、dependency
  优先的 create/update 调度和反向 destroy 调度。Dependency 只控制排序，不会触发原本已收敛的
  resource。
- 在 state schema version 2 内持久化并收敛 dependency metadata，包括 component move rebase，
  以及删除或未跟踪 target 的引用清理，使 orphan removal 保持安全的反向顺序且不保留陈旧引用。
- 新增确定性的 package `conffile_policy`：`keep`（兼容性默认值）、`replace` 和 `error`。
  package install/update 不再可能等待无人回答的 dpkg conffile prompt。
- 新增阻断式 package-to-managed-conffile-to-service 集成工作流，覆盖并行首次 apply、no-op
  收敛、真实 keep-policy dpkg upgrade、反向删除和清理。全部 23 个 case 现在分别 gate
  Debian 12、Debian 13、Ubuntu 24.04 和 Ubuntu 26.04。
- 既有配置和 resource address 保持有效，state schema 仍为 version 2，plan JSON 仍为
  `debianform.plan.alpha1`，并兼容新增 `depends_on` 字段。无需迁移。

## v0.10.0

- 为 Beta `systemd.service_unit` resource（包括 raw-content unit）新增可选的 `change_action`
  attribute。支持 `restart`、`reload` 和 `try-restart`，触发的 action 会在 plan 中显式展示。
- 将变更后的 unit write 排在 host-scoped `systemctl daemon-reload` 之前，随后执行所选 service
  action，最后收敛匹配的 `services.service`。应为 running 的新 unit 只启动一次，不会重复 restart；
  `try-restart` 不会启动 inactive service，同一 unit 的重复 action 会合并。
- 仅在命令成功后持久化 action 完成状态，因此失败的 action 会使 apply 失败，并保持待重试状态。
  既有配置和 resource address 不变，state schema 仍为 version 2，plan JSON 仍为
  `debianform.plan.alpha1`，无需迁移。

## v0.9.0

- 新增用于静态 component-root 重命名的声明式顶层 `moved` block。基于 state 的 plan 和 check
  会在内存中 rebase 旧 state；apply 则在 provider 变更前，以原子方式持久化已校验的同 host
  address move，并在所有 plan 格式中单独展示已实现的 move。
- 保持 state schema version 2 和 plan format `debianform.plan.alpha1`：move chain 保持确定性，
  cycle 和 collision 会被拒绝，provider identity、ownership 与 sensitive payload 保持不变。
  `moved` block 是显式、临时的迁移指令。

- 通用化 Preview `systemd.networkd` provider，新增按声明顺序的任意重复 section、raw
  `content`/`source`、interface reconfigure 和按 declaration identity 的 post-reload script，
  同时保留兼容语法及现有 resource/provider address。
- 保留每个 host 一次 reload、runtime netdev cleanup、active-Netplan ownership 拒绝、drift 和
  lifecycle 行为，并确保 sensitive content 在 text、JSON、HTML、state、diagnostic 和 debug
  plan 中脱敏。
- 在 text 和 HTML operation 输出中新增 `depends_on` 关系；plan JSON 仍为
  `debianform.plan.alpha1`，原本已包含 `depends_on`/`triggered_by` 字段。
- 新增可运行的 BIRD-owned WireGuard 示例和双语 DSL/迁移指南。从 `files.file` 改为原生
  networkd resource 仍是需审查的 ownership/state-address 交接，不是自动或零停机迁移。
- 新增按 component instance 求值的 artifact `source.url` 和 `source.sha256` `input.*`
  expression，覆盖 binary、archive、file、CA certificate 和 source artifact，同时避免在 plan、
  state、diagnostic、cache metadata 和 debug output 中暴露已解析的 sensitive 值。
- 修复原生 networkd netdev 的 orphan destroy；移除声明时，现在会同时删除受管 `.netdev` 文件和
  从旧 state 推导出的 runtime interface。
- 修改 `dbf fmt`，使其无需解析 required variable 即可格式化语法有效的配置，包括 sensitive
  variable；无效 HCL 会在任何选中文件被改写之前报错。
- 将 `golang.org/x/text` 更新到 0.39.0，并同步更新 `x/mod` 与 `x/tools` 依赖，以修复
  GO-2026-5970。

## v0.8.1

- 为所有维护中的 Markdown 文档新增完整英文版本，并在全仓提供双向语言选择器和同语言导航。
- 新增双语文档政策和 `make docs-check` CI 门禁，覆盖 73 对文档、结构一致性、英文文档中的意外中文
  正文和本地链接完整性。
- 在既有双语 README 和 docs 目录之外，将中英文 CHANGELOG 和 SECURITY 一并加入 GoReleaser
  归档、curl 安装、`make install` 和 Homebrew package data。
- 这个文档和打包补丁不改变 CLI、DSL、resource address、state schema version 2、plan format
  `debianform.plan.alpha1` 或受管目标支持语义。

## v0.8.0

- 新增 Ubuntu 26.04 LTS（`resolute`）amd64 Server 作为 Preview 受管目标，并设置独立的阻塞式
  20 case libvirt 矩阵和目标 gate。同一提交继续保持 Debian 12、Debian 13 和 Ubuntu 24.04
  的 20/20 覆盖。
- 验证了官方发布的 Ubuntu 26.04 cloud image、APT 和 Docker `resolute` 仓库、共享 provider、
  对原生 Netplan 冲突的拒绝，以及由操作者预先准备的原生 systemd-networkd 工作流，且没有
  回退到 `noble`。
- 新增 Ubuntu 26.04 Preview 快速开始和可运行的非网络示例。管理仍仅限 root；Ubuntu arm64/桌面版、
  Netplan/NetworkManager 管理、sudo/become 以及 Ubuntu 原地升级仍不受支持。

## v0.7.0

- 新增 Ubuntu 24.04 LTS（`noble`）amd64 作为 Preview 受管目标，并设置独立的阻塞式 20 case
  libvirt 矩阵；Debian 13 仍是主要和默认目标，Debian 12/13 amd64 仍为 Beta。
- 新增显式目标 `platform.distribution` 和 `platform.version` facts、可识别 Ubuntu 的 Docker
  官方仓库选择，以及完整受管目标矩阵中的共享 provider 兼容性。
- 新增只读的 Ubuntu 网络 ownership 预检。DebianForm 不管理或迁移 Netplan；在 DebianForm
  管理 networkd 声明前，原生 systemd-networkd 目标必须由操作者预先准备。
- 新增 Ubuntu Preview 快速开始和可运行示例。此兼容性变更不改变既有 resource address、plan
  format、state schema 或 Debian 离线默认值。
- 修复 component 文件 source 的 graph 排序，确保一个受管 source 文件先于读取它作为输入的另一
  component 应用。
- 将 `golang.org/x/sync` 从 0.14.0 更新到 0.22.0。

## v0.6.0

- 新增顶层 `script` 声明和显式 `global.script.<name>` 引用，使不同 component 拥有的文件可以
  共享一个 host-scoped `mode = "once"` operation。
- 共享 script operation 由解析后的声明和目标 host 标识，合并并去重所有触发资源，在任一触发源
  变化时运行一次，并且不会在 no-op apply 中运行。
- 保留既有 component-local script address 和行为，并为未知引用、不支持的根 script 字段及
  component input 作用域违规新增面向 source 的校验。
- 新增可复用的原始 systemd-networkd 示例和真实 Debian 12/13 libvirt 覆盖。CI 现在以 40 job
  矩阵对每个受管目标的全部 20 个 case 设置 gate。

## v0.5.0

- 新增 Debian 12 amd64 作为 Beta 受管目标。CI 现在以 38 job 阻塞矩阵在 Debian 12 和 Debian 13
  amd64 上运行相同的 19 个 libvirt case；Debian 13 仍是主要和默认目标。
- 破坏性变更：移除 `docker.package.source = "debian"`。使用该值的既有配置现在会在 SSH 或 state
  访问前本地校验失败。省略 `source` 可使用默认 Docker 官方仓库；当 DebianForm 不应安装 Docker
  package 时使用 `"none"` 或 `"custom"`。
- 迁移：从 Debian 的 Docker package 切换到 Docker 官方 package 可能替换已安装的 package 并中断
  daemon。应用前先运行在线 plan，审查停机和 package 变更，并备份 Docker 数据。

## v0.4.0

- 破坏性变更：将 host、profile、component 和 component instance label 限制为合法 HCL identifier。
  使用 FQDN、IP 地址、路径、空白或标点作为 label 的配置必须换成稳定的逻辑 identifier，并把远端地址
  保留在 `ssh.host`。
- 变更 `apply`：preview 获准后获取 state lock 并重新计算执行计划。如果持锁计划发生变化，DebianForm
  会在修改 host 或 state 前打印计划并再次请求批准。
- 变更 `check`：在 state read 和 provider inspect 的整个周期持有每个目标 host 的 state lock，
  防止观察到进行中的 apply。
- 为 graph operation、state record 以及 plan JSON change/operation 新增显式 host 字段，多 host plan
  不再从 resource address 字符串推断 ownership。
- 修复 SSH state locking：使用原子、可续租的 version 2 lease、受 guard 保护的 stale takeover、
  精确 deadline，并显式返回续租或 cleanup 失败。
- 修复 state 校验：在 provider inspect 或 write 前拒绝不支持的 schema、顶层 host 不匹配和 foreign
  resource record。
- 修复 state revision 跟踪：每次成功 backend write 恰好推进并返回一个 committed serial，失败写入
  不改变可见 revision。
- 修复每 host 执行容量获取：unsafe resource 原子预留全部 host slot，不再因部分预留发生死锁。
- 修复 sensitive APT source、APT signing key 和 nftables content，确保派生明文不会出现在 plan、
  state、debug output 或 diagnostics 中；这些字段现在会拒绝不支持的 ephemeral 值。

## v0.3.0

- 新增受管 `system.timezone` 和 `system.locale` resource；在线 plan、apply 和 check 现在会收敛显式
  声明的 host timezone 和系统 `LANG`，同时保持省略的设置不受管理。
- 破坏性变更：移除旧 DSL alias `system.architecture` 和 `system.codename`；使用
  `platform.architecture` 和 `platform.codename` 声明目标 platform facts。
- 破坏性变更：移除旧 expression alias `target.system.architecture`、`target.system.codename`、
  `self.system.architecture` 和 `self.system.codename`；改用 `target.platform.*` 或
  `self.platform.*`。持久化 state facts 仍位于 `facts.system.*`。

## v0.2.0-alpha.3

- 新增交互式 SSH apply 调试器和用于远端诊断的 `debug run` 命令，包括彩色调试器输出和更安全的
  失败调用恢复。
- 允许 `locals` 值引用变量和其他 locals，并为依赖排序与循环提供校验覆盖。
- 新增 component script output 的 drift detection，并更新相关 graph、hostspec、plan 和 text golden
  覆盖。
- 将混合 Docker Compose project 状态报告为 degraded，而不是把部分 healthy/running 的 service 集合
  当作完全健康。
- 改进人类可读的 plan/delete 输出和 SSH 排障提示。
- 更新 checkout、setup-go、cache 和 provenance attestation workflow 所固定的 GitHub Actions 依赖。

## v0.2.0-alpha.2

- 将默认在线 SSH host 并发限制为 4，覆盖 fact discovery、state lock/read、host inspect 和 apply
  阶段，同时保留 `--parallel` 供显式调整。
- 允许后续 host 在较早 host 认证失败后重试初始 SSH/auth 路径，不再全局缓存第一次认证失败。
- 记录新的 apply 并发默认值和使用 1Password/大量 agent identity 时的 SSH 排障指导。

## v0.2.0-alpha.1

- 新增并行 host plan 和批量 host inspect 路径，加快多 host 在线运行。
- 将 `--parallel` 应用于 fact discovery，并在非交互运行中禁用交互式 SSH prompt。
- 新增 SSH ControlMaster multiplexing 和短 control path 目录及 cleanup，提高重复 SSH 命令性能。
- 修复 SSH 执行，保留传入的 `PATH`、串行化初始 auth 设置并更可靠地探测 virtual provider。
- 新增 APT virtual package libvirt 覆盖，并提高 libvirt 重试行为的韧性。

## v0.1.0-beta.8

- 新增带 `on_change` 触发模式的 component `script` operation，使 component 能在受管输入变化时运行
  自定义 hook。
- 新增 graph 和 engine 对 component script operation 的计划与执行支持。
- 新增 script/on_change 示例和实施文档。

## v0.1.0-beta.7

- 新增向可重复 `-f` flag 传递目录的支持，将每个目录展开为其直属 `.dbf.hcl` 文件。
- 新增按目录自动加载变量，使目录展开的配置能够一致使用同目录 `.auto.dbfvars` 文件。
- 新增多目录 libvirt 覆盖，并更新快速开始 demo 录制。

## v0.1.0-beta.6

- 为人类可读的 plan、progress 和 warning 输出新增样式化 badge、更丰富的 ANSI text rendering 和可选
  Unicode status symbol。
- 新增 systemd service 扩展，并扩大 systemd drop-in、environment file、timer、socket、path unit
  和 tmpfiles 的 libvirt 覆盖。
- 更新可运行 fleet 示例和 README 快速开始 demo 产物。

## v0.1.0-beta.5

- 为 `plan`、`apply` 和 `check` 文本输出新增 `--color=auto|always|never`，同时保持 JSON 和 HTML
  输出没有 ANSI escape。
- 为 plan 输出新增 delete behavior diagnostics，使删除类动作可以标识其行为是 forget state、移除受管
  artifact、恢复原始内容、执行 destructive delete，还是具有 external side effect。
- 将内部 v2 package 和示例文件重命名为规范的 `internal/core` 与 `examples/*.dbf.hcl` 布局。
- 新增 core graph plan/apply engine 路径，并为规范布局更新示例、支持矩阵、CLI 文档和用户手册链接。

## v0.1.0-beta.4

- 新增在线 `plan`、`apply` 和 `check` progress logging 到 stderr，使长时间 SSH 操作能够展示 active
  host、phase 和 resource action，同时不改变机器可读 stdout。
- 新增 CLI 和 DSL 文档示例的可运行覆盖，包括更新后的 DSL reference 和支持矩阵措辞。

## v0.1.0-beta.3

- 为可复用 component 新增 file 和 secret path override 支持，包括 WireGuard peer map 示例。
- 当 desired ownership 和 mode 匹配时，允许重复 component instance 安全共享目录。
- 完成 Docker source、package source、daemon config、Compose project 和 user membership loop，并扩大
  libvirt 覆盖。
- 新增兼容性和迁移政策，覆盖 CLI/DSL 兼容性、state schema migration rule 和 plan JSON format
  兼容性。
- 新增安全模型文档，覆盖仅 root SSH、permission boundary、secret handling、state/lock behavior 和
  vulnerability response。
- 新增 `.deb` 与 APT repository 可行性计划。
- 新增 Debian 版本和 architecture 支持策略。
- 新增 Linux Homebrew best-effort 验证政策。

## v0.1.0-beta.2

- 自动把 beta release 标记为 GitHub prerelease。
- 忽略 GoReleaser 的 `dist/` 输出目录，避免 Go VCS metadata 把 release binary 标记为 dirty。

## v0.1.0-beta.1

- DebianForm 版本线的第一个公开 beta / public preview release。
- 包含 `validate`、`fmt`、`plan`、`apply`、`check`、`version`、`component inspect` 和
  `variable inspect` 的 CLI 流程。
- 支持 `host`、`profile`、`component`、`locals` 和 `variable` 模型，包括 profile/host merge、
  component input、validation warning 和 sensitive metadata propagation。
- 提供通过 SSH 的在线 plan/apply/check，包含 runtime facts、observed drift detection、state locking、
  state persistence 和离线 plan preview。
- Debian 13 是最高优先级受管目标系统，当前目标 host 重点为 amd64。
- 发布 Linux 和 macOS 的 amd64/arm64 产物，以及 checksums、cosign keyless checksum bundle、SBOM
  和 GitHub provenance attestation。
- 提供 Homebrew 和 curl installer 路径，包括 version pinning、checksum verification、dry-run、
  自定义安装目录和发布后验证 job。
- 包含 BBR、APT source、file、nftables、systemd、user/group、component input、source build、
  shadowsocks-rust 和 WireGuard/networkd pattern 的可运行示例。

已知 beta 限制：

- 这不是 stable/GA release。CLI、DSL、state shape 和 plan JSON 在 stable 前仍可能变化。
- Debian 13 是主要受管目标。其他 Debian 版本和非 Debian 目标不在 beta 支持承诺内。
- 受管目标 host 当前优先支持 amd64。会构建 Linux arm64 release artifact，但在增加真实 arm64 runner
  或 host 前，Linux arm64 installer 验证仍是 best-effort。
- 当 runner 不提供 Homebrew 时，Linux Homebrew 验证为 best-effort。
- 此 beta 不包含 `.deb` package 和 apt repository。
- Stable 级 compatibility policy、state migration policy 和 operations recovery 文档仍待完成。
