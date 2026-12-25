# DebianForm State

<p align="right"><a href="state.md">English</a> | <strong>简体中文</strong></p>

DebianForm 为每台 host 保存独立的远端 JSON state：

```text
/var/lib/debianform/state/<host>.json
```

对应的租约文件、兼容锁目录和内部 guard 文件为：

```text
/var/lock/debianform/state/<host>.lock
/var/lock/debianform/state/<host>.lock.d/
/var/lock/debianform/state/<host>.lock.d/owner.v2
/var/lock/debianform/state/<host>.lock.guard
```

这些路径由默认 lock path 派生；通常不需要在配置中写 `state` block。需要自定义远端 state 或 lock
位置时，可以在 host 中覆盖：

```hcl
host "server1" {
  state {
    path      = "/var/lib/debianform/state/server1.json"
    lock_path = "/var/lock/debianform/state/server1.lock"
  }
}
```

## State Schema

state 顶层字段：

- `version`: 当前为 `2`。
- `host`: host label。
- `serial`: 每次成功提交 state write 时恰好递增 1。
- `updated_at`: UTC RFC3339。
- `facts`: 运行时探测到的主机事实。DSL 中目标平台 facts 写作 `platform.architecture`
  和 `platform.codename`；state schema 仍以 `facts.system.*` 保存这些值。
  `facts.system.hostname` 是 observed value，不等同于配置中的 desired `system.hostname`。
  配置省略 `system.hostname` 时，DebianForm 不管理远端 hostname。
- `resources`: 以稳定 address 为 key 的资源记录。

资源记录保存：

- `host`；兼容的 version 2 记录可以省略，读取时会归一为顶层 `host`。
- resource kind、provider type 和仅供调试的 provider address。
- ownership。
- 经过脱敏的 desired 和 desired digest。
- 必要的 observed 摘要。
- lifecycle、更新时间和执行顺序。

secret content、sensitive component input 明文，以及由 sensitive input 派生的 files、
systemd unit、APT source/signing key 或 nftables content 不会写入 state。SSH 私钥、
命令日志和 lock 租约同样不会写入 state。敏感 content 只保存 `content_sha256`、
`content_bytes` 等摘要字段，用于 drift 比对和 no-op 判断。

运行中的 Docker Compose project 会记录 `content_digest`：对 Compose 文件和 env 文件的路径及内容哈希
计算出的单个 SHA-256，表示该 project 上一次收敛时使用的内容。与其他内容哈希一样，它不是加密，
应相应地保护 plan 和 state。

- apply 更新 project 之前会先清空已记录的摘要。如果 apply 失败，即使文件已经写入，下一次 apply 也会
  再次执行 `docker compose up -d`。
- 旧版本写入的记录没有该摘要。如果主机上的文件已与配置一致，plan 不显示变更，下一次 apply 会补上摘要。
  DebianForm 无法判断这类 project 此前是否错过了内容变更；如果错过，请手动执行一次
  `docker compose up -d`。

当[重建 networkd 链路](dsl-reference.zh.md#重建链路)的 apply 尚未完成时，受影响的 networkd resource 会在
`observed` 中记录 `activation_pending`，即尚未成功的 operation 地址。该列表在文件变更前写入，每个
operation 成功后移除对应条目。下一次 apply 会继续剩余的 operation，并且仅当某条链路的重建仍在列表中时
才会删除该链路。

## 读取校验

state 是 ownership 和远端操作目标的安全边界。不存在或内容为空的 state 文件会被视为当前 host 的
空 version 2 state；任何非空 state 必须同时满足：

- 顶层 `version` 必须恰好为 `2`。缺失、旧版本和未知较新版本都会被拒绝。
- 顶层 `host` 必须存在，并与当前请求的 host label 完全一致。
- 每条 resource 的 `host` 可以省略，也可以与顶层 `host` 一致；省略值会在内存中显式归一化，
  指向其他 host 的值会被拒绝。

这些检查在 JSON decode 后执行，engine 也会再次校验任意 backend 返回的 state。校验失败发生在
provider inspect、state write 和远端资源变更之前；CLI 不会用当前 schema 重写无法识别的 state。

当前没有旧 state schema 的自动迁移器。遇到旧版本时，应先备份原 state，并使用能读取该版本的
DebianForm 或经过审查的手工迁移流程；遇到较新版本时，应升级 DebianForm。不要通过删除或篡改
`version`、`host` 绕过检查。

## 声明式 Address 重构

顶层 `moved` block 只改变 state key，不会重命名对应的远端对象。component-root move 会把每条
匹配的 resource 和已持久化 script-output entry 移到 destination prefix，同时保留 address suffix。
prefix 匹配按 address segment boundary 进行，因此 `component.old` 不会匹配 `component.oldish`。
`component.link["a"]` 这样的端点只选择一个 `for_each` instance。

迁移会完整保留 ownership、lifecycle、observed 远端字段、时间戳和 order。DebianForm 只重算
从 graph address 派生的 metadata：desired `component`、对应 digest、匹配的 observed desired
digest 和 `provider_address`。file path、package name、service unit、observed hash 或 operation
output 等远端身份字段不会被改写。

解析是幂等的：

- source 存在、destination 不存在：迁移所有匹配 entry。
- source 不存在、destination 存在：视为该 host 已迁移。
- 两者都不存在：不伪造 state，按正常规则 plan desired resource。
- 两者都存在：失败，不合并也不丢弃任一 entry。

在线 `plan` 会在 provider inspect 前只对内存视图解析 move，绝不写 state。`check` 在持有 host lock
时使用同一只读视图，并把 pending move 视为 drift。`apply` 先在 lock 内构建 plan，把 move 纳入
approval，然后在任何 provider mutation 前，为该 host 原子持久化所有 realized move 和本轮新发现的
facts。选择多台 host 时，所有 host 都完成这个 preparation barrier 后才会开始 provider mutation。

move-only apply 对该 host 恰好执行一次 state write，`serial` 只增加 1。写入失败时旧原子文件仍然
有效，provider action 不会开始；后续 provider action 失败时已提交的 move 可以保留，重试会把已迁移
host 视为无 pending move。原子性以 host 为边界，因此 multi-host 重试可能同时遇到已迁移和未迁移 host。

## Ownership

- `managed`: DebianForm 创建或管理的资源；从配置移除后销毁。
- `adopted`: 远端原本已存在的资源；从配置移除后只清理 state。
- `external`: 只用于依赖或观测；不销毁远端对象。

显式 `ensure = "absent"` 与从配置移除不同。前者请求删除远端对象，后者根据
ownership 决定 destroy 或 forget。`lifecycle.prevent_destroy` 会在 plan 阶段阻止
delete 和 destroy。

### 不使用 `moved` 的地址变化

如果某条记录的地址已不在配置中，但同一主机上仍有期望资源管理同一个远端对象，则不会销毁该对象。
比较依据是真实标识：文件或目录路径、软件包、用户、用户组、service unit、Compose project、
组成员关系，或 authorized key（类型和内容，不含注释）。不同 kind 也可以匹配，例如路径相同的
`files.file` 与原生 networkd resource。

plan 会在新地址显示 `adopt`，在旧地址显示 `forget`；只有期望内容不同时才会修改远端对象：

- 新记录继承旧的 ownership：`managed` 资源以后从配置移除时仍会销毁，`adopted` 资源仍只会
  forget。原本就不会被销毁的记录（例如 `on_destroy = "keep"` 的 `apt_source_file`）不会让其他
  kind 的资源获得 `managed` ownership。
- 新记录写入后才会移除旧记录。如果新资源 apply 失败，旧记录会保留，供下次重试使用。
- 旧记录上的 `lifecycle.prevent_destroy` 不会阻止这种变化，因为没有对象被销毁。此后以新声明的
  `lifecycle` 为准；要继续保护，请在新声明中保留该 block。
- `ensure = "absent"` 的期望资源不会保留该对象。

重命名整个 component instance 时仍应使用 `moved`，它还会处理由 instance 名称派生的路径和
script output。

## Locking

获取锁时，DebianForm 使用不会在正常 unlock 时删除的 `<lock_path>.guard` 和 `flock`
串行化 lease 的读取、续租、接管和删除。version 2 JSON lease 先完整写入同目录临时文件，再通过
`mv` 原子发布；其中包含 base64 编码的 owner、pid、随机 token、`lease_expires_at_unix` 和完整性校验值。
fresh acquisition 仍用排他的 `mkdir <lock_path>.d` 作为旧版/新版共同识别的原子桥，赢家随后写入
带 token 和 checksum 的 `.d/owner.v2` marker。获取 SSH 调用返回后还会同步续租并重新验证一次
lease 与 marker，确认远端 lease 仍归当前 token 才把 lock 返回给 engine。
每次成功续租也会刷新 marker 的 mtime，使 incomplete recovery 的宽限期从最近一次 holder 活动计算。

等待锁的 timeout 与 lease TTL 相互独立。默认 lease TTL 是 2 分钟，每 30 秒续租一次；因此长时间
apply 不会因为 `--lock-timeout` 到期而丢锁。兼容字段 `expires_at_unix` 固定为 `0`，防止不认识
version 2 协议的旧客户端把仍在续租的 lease 当成 stale lock。

- 同一 host 的第二个 apply 会等待并在 lock timeout 后失败。
- version 2 lock 过期后只能在 guard 临界区内重新校验并原子接管，同时向 stderr 输出 stale lock 提示。
- 新鲜的半写或损坏 version 2 lease 会保守等待；只有 `.d/owner.v2` 可验证的 incomplete lock
  才能在超过恢复宽限期后接管。
- 无 marker 的 lock dir、legacy 或未知格式 lease 不会自动接管，必须先确认没有 holder，再人工备份和清理。
- unlock 必须匹配 token；token 不匹配时不会删除 lock 文件或目录。
- lock 文件不参与 plan diff，也不写入 state。

state 使用临时文件写入并通过同目录 `mv` 原子替换。apply 每成功执行一个资源节点后
立即写回 state，因此中途失败时 state 只包含已经成功的节点。

写入前，`state.PrepareWrite` 会在严格归一化后的副本上推进 `serial` 并更新 `updated_at`；
`state.Encode` 只校验和序列化，不改变 revision。backend 只有在持久化成功后才返回这个
committed state，engine 随后用它替换内存快照。写入失败时，候选 revision 不会进入调用方
可见 state，使用原快照重试仍只增加 1。一次 operation 返回多条 output 时，这些 output 在
同一次 state write 中提交，因此合计只推进一次 `serial`。host facts 的持久化也是独立的
成功 state write，会单独推进一次 `serial`。

state schema 兼容性、版本检测、自动迁移、备份和回滚边界见
[compatibility policy](compatibility-policy.zh.md)。
