# DebianForm DSL Reference

<p align="right"><strong>English</strong> | <a href="dsl-reference.zh.md">简体中文</a></p>

This document lists the directives, fields, defaults, and constraints supported
by the current `.dbf.hcl` implementation. See the
[user manual](user-manual/README.md) for tutorials, the [CLI manual](cli.md) for
command-line options, and the [support matrix](support-matrix.md) for capability
status.

Examples marked with `<!-- dbf-test:... -->` are extracted into temporary
directories by `go test ./cmd/dbf`, which runs the commands in each marker.

## Top-Level Blocks

| Block | Purpose |
| --- | --- |
| `locals` | Define `local.<name>` values referenced by later expressions in the file. Nested blocks are unsupported. |
| `variable "<name>"` | Declare an external variable assigned through the CLI, environment, or a variable file. |
| `profile "<name>"` | Reusable host-configuration fragment imported by a profile or host. |
| `component "<name>"` | Reusable resource template with typed inputs and optional artifact installation. |
| `moved` | Declaratively migrate state from one component instance address to another. |
| `host "<name>"` | Target-host configuration entry point. |

The `<name>` of a `profile`, `component`, `host`, or explicitly mounted component
instance must be a valid HCL native identifier. Unicode identifiers and hyphens
after the first character are allowed, for example `主机一` and `edge-1`. Empty
strings, `.`, `..`, FQDNs, slashes, quotes, and whitespace are invalid labels.
A host label is a stable logical name used in resource addresses and default
state/lock filenames. Put a remote FQDN or IP address in `ssh.host`:

```hcl
host "web-prod" {
  ssh {
    host = "web.example.com"
  }
}
```

Both `profile` and `host` support `imports = [profile.name]`. Imported content
comes first and the current block overlays it. Maps merge recursively, lists
append with deduplication, and later scalar values replace earlier ones. A
`profile` cannot declare `system.hostname`, `platform.distribution`,
`platform.version`, `platform.architecture`, or `platform.codename`.

A `host` or `profile` supports two component-mount forms. The shorthand uses the component
name as the instance name; the explicit form chooses an instance name and
passes inputs.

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

#### Repeated mounts with for_each

`for_each` on an explicit `component` mount creates one instance per key. It is
available only there, not on resources or shorthand mounts:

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

- `for_each` accepts a map, an object, or a set of strings such as
  `toset(["a", "b"])`. A list of distinct strings also works, because locals and
  variables hold sets as lists. For sets, `each.value` equals `each.key`.
- `inputs` and `staging_root` can use `each.key` and `each.value`. `source` is the
  same for all instances. `for_each` can use locals, variables, and functions, but
  not `target` or `self`.
- Keys must be known, non-empty, and unique, and must not contain a NUL character.
  Sensitive or ephemeral keys are errors, including a map variable that is
  sensitive as a whole. Values may be sensitive and stay redacted.
- An instance is addressed by its quoted key, for example
  `host.server1.components.link["a"]...`. Special characters in a key are escaped.
  Instances are independent: adding, changing, or removing one key does not affect
  the others. Mounts without `for_each` keep their addresses.
- An empty collection creates no instances. Removed instances are destroyed like
  any removed resource, and `prevent_destroy` still blocks that.
- Two instances that manage the same path, package, or service are an error, as
  for separate mounts. Include `each.key` in names and paths. Artifact components
  have a fixed `install.path`, so a host can hold only one instance of each.
- In a profile, a later declaration without `for_each` applies to every inherited
  instance: it overrides inputs or removes them all. Adding or changing `for_each`
  on an inherited mount requires `source = force(component.name)`.

To convert existing mounts without remote changes, add a [`moved`](#moved) block
for each one.

#### Component mounts in profiles

A `profile` accepts the same two mount forms. DebianForm applies the mounts of
imported profiles first, in import order and including nested imports, and then
those of the current block. Declarations with the same instance name are
combined:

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

| Declaration | Effect on the inherited mount |
| --- | --- |
| No `source`, or the same `source` | Merges `inputs` by key; the later declaration wins. |
| A different `source` | Error that shows both locations. |
| `source = force(component.name)` | Replaces the mount, including its `inputs` and `staging_root`. |
| `source = unset()` | Removes the mount. No other attribute is allowed. |
| `inputs = { key = unset() }` | Drops the inherited value, so the input default applies. |
| `inputs = force({ ... })` | Replaces all inherited inputs. |
| `staging_root = "/path"` or `unset()` | Overrides or drops the inherited staging root. |

- An input value is replaced as a whole. Lists, maps, and objects inside an input
  are not merged, and `before()` / `after()` cannot override an inherited input.
- Omitting `source`, or using `source = unset()`, is an error when no imported
  profile mounts that instance.
- If two imported profiles mount different components under one instance name, the
  host can settle the conflict with `force()` or `unset()`.
- Required inputs, types, and validations are checked after merging, for each
  host. `target` in the component is always the final host.
- Resource addresses remain `host.<host>.components.<instance>...`. Moving an
  unchanged mount from a host to a profile plans no changes. Removing or replacing
  a mount plans the same deletions as editing the host directly.
- Errors about a mount that involves a profile list the profile and host locations.

### moved

A top-level `moved` block preserves resource identity when a host component
instance is renamed. Its endpoints are static component-root traversals:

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

`from` may name an instance that is no longer declared. `to` must name the
replacement instance on each host whose source state is migrated. Variables,
locals, interpolation, function calls, quoted addresses, resource leaves, and
host-qualified or cross-host endpoints are rejected. Only
`component.<instance>` and `component.<instance>["<key>"]` roots are supported
in this release.

The second form names one instance of a [`for_each`](#repeated-mounts-with-for_each)
mount. Use it to convert a mount, to rename a key, or to convert back:

```hcl
moved {
  from = component.link_a
  to   = component.link["a"]
}
```

`component.link` without a key names only a mount without `for_each`, not all of
its instances. To rename the label of a `for_each` mount, add one block per key.

For each applicable host, DebianForm expands the declaration into a same-host
prefix mapping. Every matching state entry keeps its suffix:

```text
host.router1.components.bird2_babel.*
  -> host.router1.components.bird2_ospfv3.*
```

The move changes persistent addresses, not remote paths, package names, service
units, or other provider identities. A host that still declares only the source
instance is left unchanged, which permits a staged rollout. A host that declares
both endpoints while source state exists is ambiguous and rejected. Source state
with no desired destination is also rejected before it can become an orphan.

Self-moves, duplicate sources, many-to-one mappings, cycles, and overlapping
prefix mappings are invalid. Acyclic historical chains such as `old -> middle`
and `middle -> current` are supported and resolved deterministically through the
final destination.

`moved` blocks are disposable migration instructions, not aliases. Keep the
block until every relevant host has been applied and an online plan/check shows
no pending moves. This is especially important with `--host`: removing the block
after migrating only one host prevents the remaining hosts from migrating. Once
all source prefixes are absent and destination prefixes are present, removing
the block does not reverse the migration.

`assert` may appear in a `profile` or `host`:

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

Assertions evaluate against the merged host spec. They can read only `self` and
support only `contains()`.

## Variables and Expressions

`variable` fields:

| Field | Required | Default | Description |
| --- | --- | --- | --- |
| `type` | Yes | None | `string`, `number`, `bool`, `any`, `list(T)`, `set(T)`, `map(T)`, `object({...})`, or `tuple([...])`. |
| `default` | No | None | Without a default, an external value is required. |
| `description` | No | `""` | Description used in inspect output. |
| `nullable` | No | `true` | Reject `null` when false. |
| `sensitive` | No | `false` | Redact in plans, state, and errors. |
| `ephemeral` | No | `false` | Each resource field defines its boundary. `files.file.content` uses write-only semantics with `content_version`; APT source/signing-key and nftables content currently reject ephemeral values. |
| `const` | No | `false` | Currently emitted as variable metadata; do not rely on it to prevent external overrides. |
| `deprecated` | No | `""` | Emit a warning when assigned explicitly from outside. |
| `validation` | No | None | Contains `condition` and `error_message`. May read only the current `var.<name>`. |

A `component input` has similar fields but does not support `ephemeral` or
`const`, and its validation may read only the current `input.<name>`. Component
resource expressions may read `input.<name>`, top-level `var.<name>`, and
`target`. `target` is the merged spec of the mounting host; common fields
include `target.name`, `target.platform.distribution`,
`target.platform.version`, `target.platform.architecture`, and
`target.platform.codename`. The old `target.system.architecture` and
`target.system.codename` have been removed; using them fails with migration
guidance toward `target.platform.*`.

Object types may use `optional(T)` or `optional(T, default)`:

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

See [Common Configuration Selection](cli.md#common-configuration-selection)
in the CLI manual for top-level variable sources, precedence, and sensitive
runtime sources.

Ordinary expressions support `path.module`, `local.<name>`, `var.<name>`, and
the functions listed in [Functions](#functions). When a
`profile` or `host` overrides imported content, `force()` replaces a list,
`before()` / `after()` control list merge order, and `unset()` removes a map or
object field.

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

### Functions

| Functions | Ordinary expressions | `templatefile()` templates | `validation` conditions | `assert` conditions |
| --- | --- | --- | --- | --- |
| `contains` | Yes | Yes | Yes | Yes |
| `merge`, `concat`, `length`, `keys`, `values`, `flatten`, `distinct`, `sort` | Yes | Yes | Yes | No |
| `join`, `split`, `format`, `replace`, `trimspace` | Yes | Yes | Yes | No |
| `cidrhost`, `cidrnetmask`, `cidrsubnet` | Yes | Yes | Yes | No |
| `toset` | Yes | Yes | Yes | No |
| `jsonencode` | Yes | Yes | No | No |
| `file`, `templatefile` | Yes | No | No | No |
| `startswith`, `endswith`, `alltrue`, `anytrue`, `regex`, `can`, `tostring`, `tonumber`, `tobool` | No | No | Yes | No |

Ordinary expressions are those in locals, resource fields, component inputs,
variable and input defaults, and variable files.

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

| Function | Result |
| --- | --- |
| `merge(map...)` | One map. Later arguments win; the merge is not recursive. |
| `concat(list...)` | One list with the elements in order. |
| `length(value)` | Number of elements in a list, set, or map, or characters in a string. |
| `contains(list, value)` | Whether the list has an element of the same type and value. |
| `keys(map)`, `values(map)` | Keys in lexical order, or values in the order of their keys. |
| `flatten(list)` | One list with all nested lists expanded. |
| `distinct(list)` | The list without repeated elements, keeping the first of each. |
| `sort(list)` | Strings in lexical order, so `"10"` comes before `"9"`. |
| `join(separator, list...)`, `split(separator, string)` | A string from lists, or a list from a string. |
| `format(spec, value...)` | A string built with `printf`-style verbs such as `%s`, `%d`, `%03d`, and `%v`. |
| `replace(string, substring, replacement)` | The string with every match replaced. |
| `trimspace(string)` | The string without leading and trailing whitespace. |
| `cidrhost(prefix, number)` | The address with that number. Zero is the first address and negative numbers count back from the last. |
| `cidrnetmask(prefix)` | The netmask in address form. |
| `cidrsubnet(prefix, newbits, number)` | The numbered subnet after extending the prefix by `newbits` bits. |

The functions follow Terraform, including these points:

- `replace()` treats a substring wrapped in slashes as a regular expression.
  `replace(local.path, "/etc/", "/srv/")` therefore matches `etc`, not `/etc/`;
  write `"/\\/etc\\//"` to match the slashes.
- CIDR functions clear host bits in the prefix and accept IPv4 and IPv6. They do
  not reserve network or broadcast addresses, so both addresses of a `/31` or
  `/127` are usable.

They differ from Terraform as follows:

- `cidrnetmask()` also accepts IPv6 prefixes.
- IPv4 octets with leading zeros, such as `192.0.02.0/24`, are rejected.
- `toset()` accepts only unique, non-empty strings in ordinary expressions and
  templates. In validation it converts elements to strings and drops duplicates.

A result is sensitive or ephemeral if it is derived from such a value. In a new
map or list, only the affected elements are marked. Once a map or list with a
sensitive element is stored in a local, reading any part of that local gives a
sensitive value. Function errors show the source location without the argument values.

`force()`, `before()`, `after()`, and `unset()` are merge modifiers, not
functions. A modifier can wrap a function call, as in `after(concat(...))`, but
cannot be used as a function argument.

## Host Domains

Unless noted otherwise, the following domains may appear in `host` and
`profile`. A `component` may use only `apt`, `packages`, `files`, `secrets`,
`directories`, `groups`, `users`, `systemd`, and `services`.

### Resource dependencies

Labeled `packages.package`, `files.file`, and `services.service` resources accept
`depends_on`, a list of static typed references to those same resource types. It adds ordering only:
a dependency is applied first, while destruction runs in reverse order. A dependency change does
not cause the dependent resource to run. Use `files.file.on_change` when a real file change should
trigger a script operation.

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

References identify declarations, not expanded graph-address strings. They resolve after profile
merge and component instantiation, then become stable host-scoped addresses in plans and state.
List-form packages such as `install = ["cron"]` cannot be referenced; use a labeled `package`
block when explicit ordering is required. Unknown, dynamic, cross-scope, sensitive, ephemeral, and
cross-host references are rejected with source locations. Explicit edges are deduplicated with
inferred edges, cycles report their full path, and unrelated resources remain parallel.

A `depends_on` entry may also reference an artifact installed by another component on the same
host as `artifact["<installed-path>"]`. This is the one supported cross-scope reference. It
resolves by installed path across the host after component instantiation, so a reusable runtime
component can be ordered strictly after the component that installs the binary it runs. The path
must match exactly one component `install.path`; unknown or ambiguous paths are rejected with
source locations. The resolved address is host-scoped and stable, and destruction inverts the
edge like any other dependency.

```hcl
component "udp2raw" {
  # ... binary artifact with install.path = "/usr/local/bin/udp2raw"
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

Intra-wave execution order is unspecified. Resources without a dependency edge between them may
run in any order, so do not rely on declaration order or address sorting. Add `depends_on` when a
resource must observe another resource's result.

DebianForm still infers domain relationships such as APT repository to cache refresh to package,
the `services.service.package` dependency, and provider-specific activation. `depends_on` is the
escape hatch for ordering that cannot be inferred. It is separate from
`lifecycle.prevent_destroy`, which blocks deletion rather than ordering it.

### ssh

Available in `host` and `profile`. Defaults are
`host = host block label`, `port = 22`, and `user = "root"`. `user` may only be
omitted, set to an empty string, or set to `"root"`.

| Field | Description |
| --- | --- |
| `host` | SSH connection name or address. |
| `port` | SSH port. |
| `user` | Management user; only root is currently supported. |
| `identity_file` | Path to an SSH identity file. |

### state

Available in `host` and `profile`. Defaults:

```text
/var/lib/debianform/state/<host>.json
/var/lock/debianform/state/<host>.lock
```

| Field | Description |
| --- | --- |
| `path` | Remote state JSON path. |
| `lock_path` | Remote state-lock path. |

### staging

Available in `host` and `profile`. The optional block selects the remote root
for component build and extraction workspaces:

| Field | Description |
| --- | --- |
| `root` | Non-empty absolute remote path used as the host/profile component staging root. |

```hcl
profile "large_artifacts" {
  staging {
    root = "/var/lib/debianform/staging"
  }
}
```

An explicit mounted component may override this value with an absolute
`staging_root`. Precedence is component instance, then host/profile, then the
operation default. With no configured root, binary extraction and source builds
retain the remote `mktemp` default, while archive installation stages under the
destination parent so its final move remains on the destination filesystem.

Staging is provider-only execution policy. It does not change resource identity
or desired state, so changing only the staging path does not reinstall a
converged artifact. Work directories are private and removed after success or
failure. A failed workspace operation reports the selected staging path and its
available space.

### system

Available in `host`. A `profile` may set only `timezone` and `locale`;
`hostname` is host-only. `hostname` is the desired managed system hostname. If
omitted, DebianForm does not manage it. `timezone` and `locale` are also desired
state: once explicitly declared, online `plan` / `apply` / `check` observes and
converges the target. Omitted values are unmanaged and do not reset the target
to defaults. `architecture` and `codename` do not belong to `system`. The old
`system.architecture` and `system.codename` have been removed and fail with
migration guidance toward `platform`.

| Field | Description |
| --- | --- |
| `hostname` | Desired managed system hostname; omission means hostname is unmanaged. |
| `timezone` | Desired system timezone, such as `UTC` or `Asia/Shanghai`; must be a relative name present under the target's `/usr/share/zoneinfo`. |
| `locale` | Desired system default locale, the `LANG` in `/etc/default/locale`, such as `C.UTF-8` or `en_US.UTF-8`. DebianForm installs/generates it when necessary and preserves unmanaged `LC_*` lines. |

### platform

Available in `host`, not `profile`. Describes target platform facts used mainly
for offline plans, assertions, target allowlist validation, Docker official
sources, and architecture-specific component sources. Online `plan` / `apply` /
`check` discovers these facts, so real-host configuration normally omits them.
An explicitly declared field is an assertion; a mismatch with discovery fails
before provider observation or mutation.

| Field | Description |
| --- | --- |
| `distribution` | `/etc/os-release` identity such as `debian` or `ubuntu`; it is never inferred from codename. |
| `version` | Distribution version such as Debian `12`/`13` or Ubuntu `24.04`/`26.04`. |
| `architecture` | dpkg architecture such as `amd64` or `arm64`. |
| `codename` | Distribution codename such as `bookworm`, `trixie`, `noble`, or `resolute`. |

An offline plan that dispatches for Ubuntu must declare the complete tuple:

```hcl
platform {
  distribution = "ubuntu"
  version      = "24.04"
  architecture = "amd64"
  codename     = "noble"
}
```

Ubuntu 26.04 uses the same fields with `version/codename` set to
`26.04/resolute`. For compatibility with existing Debian fixtures, offline
configuration that omits `distribution/version` retains historical Debian
repository defaults. This compatibility never infers Ubuntu from a codename
such as `noble` or `resolute`.

### kernel

Available in `host` and `profile`.

| Field | Description |
| --- | --- |
| `modules` | List of non-empty strings; load and persist each kernel module. |
| `sysctl` | `map(string)`; persist each sysctl and apply its runtime value. |

### packages

Available in `host`, `profile`, and `component`.

| Form | Description |
| --- | --- |
| `install = ["curl"]` | Install a package. |
| `package "<name>" { repositories = ["repo"] }` | Install a package with dependencies on named `apt.repository` resources. |

A labeled `package` block also supports `depends_on` and `conffile_policy`. The behavioral default
policy is `"keep"`, which passes `--force-confdef` and `--force-confold` to dpkg. `"replace"`
selects the package maintainer's version with `--force-confnew`. `"error"` rejects modified or
missing registered conffiles before installation and closes APT stdin so an unanswered prompt is
never possible. Changing an explicitly selected policy plans a package update.

A `package` block may include `lifecycle { prevent_destroy = true }`.

### apt

Available in `host`, `profile`, and `component`.

Fields of `repository "<name>"`:

| Field | Required | Default | Description |
| --- | --- | --- | --- |
| `uris` | When present | None | Non-empty string list. |
| `suites` | When present | None | Non-empty string list. |
| `components` | When present | None | Non-empty string list. |
| `architectures` | No | `[]` | deb822 Architectures. |
| `ensure` | No | `"present"` | `"present"` or `"absent"`. |
| `signing_key` | No | None | Nested block. When declared on a present repository, requires `url` or `content`. |

`signing_key` fields:

| Field | Description |
| --- | --- |
| `url` | Download the key; requires `sha256`. |
| `content` | Inline key content. References to sensitive values are redacted automatically; ephemeral values are currently unsupported. When `sha256` is also supplied, validate the content digest. |
| `sha256` | 64-character hexadecimal value. |
| `path` | Keyring path; defaults to `/etc/apt/keyrings/<safe-name>.asc`. |

Fields of `source_file "<label>"`:

| Field | Default | Description |
| --- | --- | --- |
| `path` | None | Must be an absolute path. |
| `content` / `source` | None | Exactly one is required when present. References to sensitive `content` are redacted automatically; ephemeral values are currently unsupported. Relative `source` paths resolve against the configuration-file directory. |
| `owner` | `"root"` | File owner. |
| `group` | `"root"` | File group. |
| `mode` | `"0644"` | Four-digit octal string. |
| `ensure` | `"present"` | `"present"` or `"absent"`. |
| `on_destroy` | `"keep"` | `"keep"` or `"restore"`. Sensitive content cannot use `"restore"`, preventing restoration plaintext from being stored in state. |

Both `repository` and `source_file` support
`lifecycle { prevent_destroy = true }`.

### files

Available in `host`, `profile`, and `component`.

Fields of `file "<path-or-label>"`:

| Field | Default | Description |
| --- | --- | --- |
| `path` | Label | Required explicitly when the label is not an absolute path. The final path must be absolute. |
| `content` / `source` | None | Exactly one is required when present. |
| `content_version` | `""` | Required when `content` contains an ephemeral value; used for write-only change detection. |
| `owner` | `"root"` | File owner. |
| `group` | `"root"` | File group. |
| `mode` | `"0644"` | Four-digit octal string. |
| `ensure` | `"present"` | `"present"` or `"absent"`. |
| `sensitive` | `false` | Request explicit redaction; content containing sensitive or ephemeral values is redacted automatically. |
| `depends_on` | `[]` | Static package/file/service references, or a cross-component `artifact["<path>"]` reference, that must be applied before this file. |
| `on_change` | None | Component-only. May reference a component-local or root script, generating and executing an operation after an actual change. |

Supports `lifecycle { prevent_destroy = true }`.

### secrets

Available in `host`, `profile`, and `component`, but retained for compatibility
with the legacy form. New configuration should prefer
`variable + files.file content + content_version`.

Fields of `file "<path-or-label>"`:

| Field | Default | Description |
| --- | --- | --- |
| `path` | Label | The final path must be absolute. |
| `source` | None | Required when present; relative paths resolve against the configuration-file directory. |
| `owner` | `"root"` | File owner. |
| `group` | `"root"` | File group. |
| `mode` | `"0600"` | Four-digit octal string. |
| `ensure` | `"present"` | `"present"` or `"absent"`. |

Supports `lifecycle { prevent_destroy = true }`. Use emits a deprecation warning.

### directories

Available in `host`, `profile`, and `component`.

Fields of `directory "<absolute-path>"`:

| Field | Default |
| --- | --- |
| `path` | Label | Absolute path to manage. Required explicitly when the label is not an absolute path. |
| `owner` | `"root"` |
| `group` | `"root"` |
| `mode` | `"0755"` |
| `ensure` | `"present"` |

Supports `lifecycle { prevent_destroy = true }`.

### groups

Available in `host`, `profile`, and `component`.

Fields of `group "<name>"`:

| Field | Default | Description |
| --- | --- | --- |
| `gid` | `""` | Optional GID. |
| `system` | `false` | Create a system group. |
| `ensure` | `"present"` | `"present"` or `"absent"`. |

Supports `lifecycle { prevent_destroy = true }`.

### users

Available in `host`, `profile`, and `component`.

Fields of `user "<name>"`:

| Field | Default | Description |
| --- | --- | --- |
| `uid` | `""` | Optional UID. |
| `home` | `""` | Optional home directory. |
| `shell` | `""` | Optional shell. |
| `group` | `""` | Primary group; a group with a different name must be declared. |
| `groups` | `[]` | Supplementary groups. |
| `system` | `false` | Create a system user. |
| `ssh_authorized_keys` | `[]` | Authorized-key list. |
| `ensure` | `"present"` | `"present"` or `"absent"`. |

Supports `lifecycle { prevent_destroy = true }`.

### systemd

Available in `host`, `profile`, and `component`.

`unit "<name>"` manages a raw unit file at
`/etc/systemd/system/<name>`.

| Field | Default | Description |
| --- | --- | --- |
| `name` | Label | Resolved unit file name. May interpolate component inputs; when omitted the block label is used. |
| `content` / `source` | None | Exactly one is required when present. |
| `owner` | `"root"` | File owner. |
| `group` | `"root"` | File group. |
| `mode` | `"0644"` | Four-digit octal string. |
| `ensure` | `"present"` | `"present"` or `"absent"`. |

`service_unit "<name>"` generates or manages a `.service` unit and appends
`.service` to the name automatically.

| Field | Default | Description |
| --- | --- | --- |
| `name` | Label | Resolved service unit base name. May interpolate component inputs; `.service` is appended unless the value already contains a dot. |
| `content` / `source` | None | Raw-unit mode; cannot combine with structured fields. |
| `description` | Unit name without `.service` | `[Unit] Description=`. |
| `run` | None | Required in structured mode; a string or string argv list. |
| `type` | None | `simple`, `exec`, `forking`, `oneshot`, `dbus`, `notify`, `notify-reload`, or `idle`. |
| `user` / `group` | None | `[Service] User=` / `Group=`. |
| `working_dir` | None | `[Service] WorkingDirectory=`. |
| `environment` | `{}` | `map(string)`, rendered as `Environment=`. |
| `restart` | None | `no`, `on-success`, `on-failure`, `on-abnormal`, `on-watchdog`, `on-abort`, or `always`. |
| `restart_delay` | None | `[Service] RestartSec=`. |
| `change_action` | None | Run `restart`, `reload`, or `try-restart` after this unit changes and daemon-reload completes; inactive services remain stopped. |
| `wants` / `after` | `[]` | `[Unit] Wants=` / `After=`. |
| `wanted_by` | `["multi-user.target"]` | `[Install] WantedBy=`; an empty list omits the Install section. |
| `stdout` / `stderr` | None | StandardOutput/StandardError. |
| `owner` | `"root"` | Unit-file owner. |
| `file_group` | `"root"` | Unit-file group. |
| `mode` | `"0644"` | Four-digit octal string. |
| `ensure` | `"present"` | `"present"` or `"absent"`. |

Both `unit` and `service_unit` support
`lifecycle { prevent_destroy = true }`.

`change_action` is available only on `service_unit`, in both raw and structured
modes. Its operation appears explicitly in the plan. The graph writes the unit,
runs `systemctl daemon-reload`, conditionally applies the selected action to an
active service, and only then reconciles a matching `services.service`. A newly
created inactive unit is therefore started once by `state = "running"`, without
an extra restart. A failed action fails apply and remains pending for the next
apply. `reload` requires the unit to support reload.

#### systemd.networkd

`systemd { networkd { ... } }` generates networkd files and manages
`systemd-networkd.service`. This provider is Preview. On Ubuntu it is limited to
operator-prepared native-networkd targets; active Netplan ownership is rejected before changes.

| Field | Default | Description |
| --- | --- | --- |
| `enable` | `null` | Whether to enable systemd-networkd. |

Each `netdev` or `network` uses exactly one content form: compatibility attributes, generic
`section "<identity>"` blocks, or one raw `content`/`source` attribute. These forms are mutually
exclusive. Existing compatibility syntax and resource addresses remain supported.

Fields of `netdev "<label>"`:

| Field | Default | Description |
| --- | --- | --- |
| `path` | `/etc/systemd/network/<label>.netdev` | Must be an absolute path. |
| `netdev` | `{}` | Compatibility form rendered as `[NetDev]`; when present, must contain `Name` and `Kind`. |
| `wireguard` | `{}` | Compatibility form rendered as `[WireGuard]`; inline `PrivateKey` is forbidden, so use `PrivateKeyFile`. |
| `wireguard_peer "<label>"` | None | Compatibility block rendered as `[WireGuardPeer]`; inline `PresharedKey` is forbidden. |
| `section "<identity>"` | None | Generic structured section; one rendered `[NetDev]` with `Name` and `Kind` is required. |
| `content` / `source` | None | Raw escape hatch; exactly one may be set. A raw netdev must contain `[NetDev]` `Name` and `Kind`. |
| `sensitive` | `false` | Marks raw content sensitive; automatically enabled for sensitive expressions. |
| `activation` | None | Optional recreate, reconfigure, and post-reload behavior around a shared reload. |
| `owner` / `group` | `"root"` / `"root"` | File owner/group. |
| `mode` | `"0644"` | Four-digit octal string; sensitive generic/raw content defaults to `"0600"`. |
| `ensure` | `"present"` | `"present"` or `"absent"`. |

Fields of `network "<label>"`:

| Field | Default | Description |
| --- | --- | --- |
| `path` | `/etc/systemd/network/<label>.network` | Must be an absolute path. |
| `match` | `{}` | Compatibility form rendered as `[Match]`; required when present. |
| `network` | `{}` | Compatibility form rendered as `[Network]`; required when present. |
| `section "<identity>"` | None | Generic structured section. Multiple identities may render the same section name. |
| `content` / `source` | None | Raw escape hatch; exactly one may be set. `source` is relative to the declaring file. |
| `sensitive` | `false` | Marks raw content sensitive; automatically enabled for sensitive expressions. |
| `activation` | None | Optional reconfigure and post-reload behavior after a shared reload. |
| `owner` / `group` | `"root"` / `"root"` | File owner/group. |
| `mode` | `"0644"` | Four-digit octal string; sensitive generic/raw content defaults to `"0600"`. |
| `ensure` | `"present"` | `"present"` or `"absent"`. |

Fields of generic `section "<identity>"`:

| Field | Default | Description |
| --- | --- | --- |
| `name` | None | Required rendered section name. The block label is stable DebianForm identity and is not rendered. |
| `settings` | None | Required map of string, number, boolean, null, or lists of scalar values. |

Generic sections render in declaration order. Setting keys render in lexical order; lists render as
repeated keys in list order; booleans render as `yes`/`no`; null values are omitted. Unknown but
syntactically valid section names and settings are accepted. Names, keys, and scalar values reject
newline/NUL injection. Generic inline `PrivateKey` or `PresharedKey` requires a sensitive expression;
file-backed directives remain recommended. Ephemeral values are unsupported.

Fields of `activation`:

| Field | Default | Description |
| --- | --- | --- |
| `recreate` | `[]` | `netdev` only. Links of this netdev to delete before the reload, so that networkd creates them again with the new content. |
| `reconfigure` | `[]` | Interface names to union, deduplicate, sort, and run with `networkctl reconfigure` after reload. |
| `post_reload` | None | `script.<name>` or `global.script.<name>` using a `mode = "once"` script without outputs. |

Changed files share one host reload. Runtime links for deleted netdevs are removed after reload,
then reconfigure operations run deterministically, followed by each declaration-identity post-reload
script once. No relevant change produces no activation; `check` is observational; offline plans show
the operation graph. Both resources support `lifecycle { prevent_destroy = true }`.

##### Recreating a link

networkd does not apply every netdev setting to a link that already exists. `networkctl reconfigure`
refreshes addresses and routes, but a new WireGuard MTU or peer endpoint can stay unused although the
file on disk is correct. `recreate` handles these changes:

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

When the content of the netdev file changes, apply writes all changed files, deletes the listed links
that exist, reloads networkd once, waits up to 30 seconds for each link, and then runs reconfigure
operations and post-reload scripts. The plan shows the deletion in the reload operation and one
`recreate["<link>"]` operation per link.

- **Traffic on the link is interrupted**, and anything that networkd does not manage on it is lost,
  such as addresses and routes added by hand. If the SSH connection of DebianForm uses the link,
  apply can lose its connection. The deletion and the reload run as one remote command, so networkd
  still recreates the link, but a configuration that does not bring the tunnel back locks you out.
  Use another path or keep console access.
- Only links that the netdev creates are accepted: its `[NetDev]` `Name`, and for `veth` and `vxcan`
  also the `[Peer]` `Name`. Kinds that networkd creates through an underlying link, such as `vlan`,
  `macvlan`, and tunnels without `Independent=yes`, are rejected because a reload does not bring them
  back.
- A link in both `recreate` and `reconfigure` is only recreated when recreation is due, because
  networkd configures a new link from scratch. Otherwise it is reconfigured.
- Changing only the owner, group, or mode, adopting an existing file, and adding `recreate` do not
  recreate the link. If the link already missed an earlier change, recreate it once by hand with
  `ip link delete` followed by `networkctl reload`.
- If a link does not return in time, apply fails, and reconfigure operations and scripts do not run.
  The next apply resumes the unfinished work even though the files match, and does not recreate links
  that already returned. Until then, `check` reports the resource as changed.
- `check` compares files, not runtime values. It does not detect a link whose MTU or endpoint was
  changed outside DebianForm.
- `recreate` has no effect with `ensure = "absent"`, which removes the link. Renaming a netdev does
  not remove the link with the old name.

See the runnable [BIRD-owned WireGuard example](../examples/bird-wireguard-networkd.dbf.hcl), the
[migration guide](networkd-migration.md), and the
[generalization contract](networkd-generalization-contract.md).

### services

Available in `host`, `profile`, and `component`.

Fields of `service "<name>"`:

| Field | Default | Description |
| --- | --- | --- |
| `name` | Label | Resolved service name. May interpolate component inputs; the unit name gains `.service` automatically. |
| `package` | `""` | Optional package dependency. |
| `depends_on` | `[]` | Static package/file/service references, or a cross-component `artifact["<path>"]` reference, that must be applied before this service. |
| `enabled` | `null` | Manage enablement when true/false; omission leaves it unmanaged. |
| `state` | `""` | `running`, `stopped`, `restarted`, or `reloaded`; omission leaves runtime state unmanaged. |

The service-unit name gains `.service` automatically. Supports
`lifecycle { prevent_destroy = true }`.

### Name overrides

`files.file.path`, `secrets.file.path`, the native networkd `path` fields,
`nftables.file.path`, `directories.directory.path`, `systemd.unit.name`,
`systemd.service_unit.name`, and `services.service.name` all override the
resource identity derived from the block label.

Overrides are evaluated in the scope where the block is declared. Inside a
component they are evaluated per mounted instance, so an expression such as
`"demo-${input.tag}"` produces a distinct resource for every instance while the
block label stays static. The resolved value, not the expression, appears in the
resource address and in the generated file, unit, or service name. Two mounts
that resolve to the same name still fail with the existing conflict diagnostic.

### nftables

Available in `host` and `profile`.

| Field | Default | Description |
| --- | --- | --- |
| `enable` | `null` | Whether to enable the nftables service. |

`main { ... }` manages `/etc/nftables.conf`, and `file "<label>" { ... }`
manages `/etc/nftables.d/<label>.nft` by default. Both use the same fields:

| Field | Default | Description |
| --- | --- | --- |
| `path` | As above | Must be an absolute path. |
| `content` / `source` | None | Exactly one is required when present. References to sensitive `content` are redacted automatically; ephemeral values are currently unsupported. |
| `owner` | `"root"` | File owner. |
| `group` | `"root"` | File group. |
| `mode` | `"0644"` | Four-digit octal string. |
| `ensure` | `"present"` | `"present"` or `"absent"`. |
| `sensitive` | `false` | Explicitly require output redaction; automatically enabled when `content` references a sensitive value. |
| `validate` | `true` | Trigger `nft -c -f`. |
| `activate` | `true` | Trigger nftables reload/activation. |

Supports `lifecycle { prevent_destroy = true }`.

### docker

Available in `host`.

Top-level fields:

| Field | Default | Description |
| --- | --- | --- |
| `enable` | `false` | Enable Docker Engine management. |
| `users` | `[]` | Users to add to the `docker` supplementary group. |

Fields of the `package` block:

| Field | Default | Description |
| --- | --- | --- |
| `source` | `"official"` | `"official"`, `"none"`, or `"custom"`. Omission uses Docker's official APT repository. |
| `channel` | `"stable"` | Only stable is currently used. |
| `version` | `null` | Parsed, but version pinning is not yet implemented. |
| `repository_url` | Select `linux/debian` or `linux/ubuntu` from the validated distribution | Available only with `source = "official"`; replaces the Docker official APT repository base URL. |
| `gpg_url` | Select the matching official repository's `/gpg` from the validated distribution | Available only with `source = "official"`; replaces the Docker official APT signing-key URL. |
| `gpg_sha256` | Official key SHA-256 for the default `gpg_url`; empty for a custom `gpg_url` | Available only with `source = "official"`; optional. A custom `gpg_url` does not inherit the official SHA, but this field enables checksum validation explicitly. |
| `remove_conflicts` | `"auto"` | `"auto"`, `true`/`"true"`, or `false`/`"false"`. |

Aliyun mirror example for Docker's official APT source:

```hcl
docker {
  package {
    repository_url = "https://mirrors.aliyun.com/docker-ce/linux/debian"
    gpg_url        = "https://mirrors.aliyun.com/docker-ce/linux/debian/gpg"
  }
}
```

The default official source selects Debian or Ubuntu URLs using online facts or
a complete offline platform tuple; it never infers distribution from codename.
Explicit `repository_url` / `gpg_url` values are not rewritten from a Debian
mirror to Ubuntu automatically. Ubuntu 26.04 must select `linux/ubuntu` with the
`resolute` suite and must not fall back silently to Ubuntu 24.04 `noble`.

These fields control the Docker Engine official APT source and signing key, not
a Docker registry mirror. They have a similar objective to
`get.docker.com --mirror`, namely using a mirror for Docker installation, but
DebianForm never runs the `get.docker.com` script. It declaratively manages the
APT source, key, packages, service, and state. With a custom `gpg_url` and no
`gpg_sha256`, DebianForm does not validate the key-file checksum. Set
`gpg_sha256` when content validation and key-content drift detection are needed.

Fields of the `service` block:

| Field | Default | Description |
| --- | --- | --- |
| `enable` | `true` | Manage docker.service enablement. |
| `state` | `"running"` | `"running"` or `"stopped"`. |

`daemon { settings = {...} }` generates `/etc/docker/daemon.json`. Settings
must be a JSON-compatible map and cannot contain sensitive or ephemeral values.

Fields of `compose "<name>"`:

| Field | Default | Description |
| --- | --- | --- |
| `enable` | `true` | Whether to manage the Compose project. |
| `state` | `"running"` | `"running"`, `"stopped"`, or `"absent"`. |
| `directory` | None | Must be an absolute path when enabled. |
| `project` | Compose label | Docker Compose project name. |
| `pull` | `"missing"` | `"never"`, `"missing"`, or `"always"`. |
| `recreate` | `"auto"` | `"auto"`, `"always"`, or `"never"`. |
| `remove_orphans` | `false` | Whether to remove orphan containers. |
| `after` | `["docker.service", "network-online.target"]` | After= for the generated service unit. |
| `wanted_by` | `["multi-user.target"]` | WantedBy= for the generated service unit. |

`compose.file` must appear exactly once without a label. Multiple
`env_file "<label>"` blocks are allowed. Both use these fields:

| Field | Default | Description |
| --- | --- | --- |
| `path` | None | Must be an absolute path. |
| `content` / `source` | None | Exactly one is required. |
| `owner` | `"root"` | File owner. |
| `group` | `"root"` | File group. |
| `mode` | File `"0644"`; env_file `"0600"` | Four-digit octal string. |

When the content of `file` or any `env_file` changes, whether it comes from
`content` or `source`, the plan also updates a `running` project. Apply writes the
files, validates them, and runs `docker compose up -d` with the configured `pull`,
`recreate`, and `remove_orphans` options. With `recreate = "auto"`, Compose decides
which containers to recreate; with `"never"`, existing containers keep their old
configuration. Changing only `owner`, `group`, or `mode` does not update the
project. Content changes do not start a `stopped` or `absent` project; the new
content takes effect when it runs again. Other files that containers bind-mount
are not tracked.

Fields of `compose.service`:

| Field | Default | Description |
| --- | --- | --- |
| `enable` | `true` | Whether to generate and manage the systemd unit/service. |
| `name` | `debianform-compose-<compose-label>` | Unit base name; `.service` is appended automatically. |

Compose labels, project names, and service names must start with a letter or
digit. Subsequent characters may be letters, digits, `_`, `.`, `@`, `%`, `+`,
or `-`.

## Component Artifacts

A `component` may contain only resources, or it may declare artifact
download/build/installation. Artifact fields:

| Field/block | Description |
| --- | --- |
| `type` | `"binary"`, `"archive"`, `"file"`, `"ca_certificate"`, or `"source"`. Required once source/extract/build/install/version is declared. |
| `version` | Version metadata included in plan/state. |
| `source ["architecture"]` | At least one. Omit the label for an architecture-independent source, or select by `platform.architecture`. Labeled and unlabeled sources cannot be mixed. |
| `extract` | Available for `binary`, `archive`, and `source`; required for `archive`. |
| `build` | Available and required only for `source`. |
| `install` | Required for artifact components. |

`source` fields:

| Field | Description |
| --- | --- |
| `url` | Non-empty URL. May reference `input.<name>`. |
| `sha256` | 64-character hexadecimal value. May reference `input.<name>`. |

`source.url` and `source.sha256` are evaluated separately for every mounted
component instance, after that instance's typed inputs have been defaulted,
normalized, and validated. An input-dependent component template may remain
unmounted; parsing the template does not require concrete input values. This
applies to `binary`, `archive`, `file`, `ca_certificate`, and `source`
artifacts. Resource addresses continue to use the host and component-instance
labels, so changing a mirror does not change resource identity.

Other artifact attributes, including `type`, `version`, `extract`, `build`, and
`install`, are still evaluated as template metadata and cannot reference
`input`. This is the current artifact-expression boundary.

`staging_root` is available only on an explicit mounted `component` block and
must be a non-empty absolute remote path. It overrides the enclosing
host/profile `staging.root` for that component instance. Shorthand mounts in a
`components` list use the host/profile value or the operation default.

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

If either source field depends on a sensitive input, DebianForm keeps its
resolved plaintext only in the in-memory provider payload. HostSpec and graph
JSON, text/JSON/HTML plans, state, diagnostics, debugger output, and cache
metadata expose only redacted values or derived digests. Literal, non-sensitive
checksums retain their existing content-addressed cache paths.

`extract` fields:

| Field | Default | Description |
| --- | --- | --- |
| `format` | Infer from URL | For `binary`: `zip`, `tar.gz`, `tar.xz`, `bz2`, or `gz`; for `archive`: `tar.gz`; for `source`: `zip`, `tar.gz`, or `tar.xz`. |
| `strip_components` | `0` | Must be at least 0. |
| `include` | `""` | Required for binary zip/tar formats; unsupported for `archive` and `source`. |

`build` fields:

| Field | Default | Description |
| --- | --- | --- |
| `commands` | None | At least one argv list; never joined through a shell. |
| `packages` | `[]` | Build-package list. |
| `working_dir` | `""` | Relative path. |
| `output` | None | Required relative path. |
| `source_name` | `""` | Relative filename for a single-file source build. |

`install` fields:

| Field | Default | Description |
| --- | --- | --- |
| `path` | None | Must be an absolute path. |
| `owner` | `"root"` | File owner. |
| `group` | `"root"` | File group. |
| `mode` | `"0644"` for `file`/`ca_certificate`; `"0755"` otherwise | Four-digit octal string. |

Installing a `ca_certificate` triggers an `update-ca-certificates` operation.

### script / files.file.on_change

A program-root `script "<name>"`, at the same level as `host` and `component`,
is a shared definition instantiated per target host. Files in different
components may reference the same root declaration:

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

Reference and shadowing rules are deterministic:

- `script.<name>` resolves a declaration local to the current component first;
  without a local declaration, it resolves the root declaration.
- `global.script.<name>` always resolves the root declaration explicitly,
  disambiguating a local declaration with the same name.
- The aggregation key is resolved declaration identity, not label text or
  command content. On one host, resources referencing the same root declaration
  merge. Different declarations never merge even when commands match. The same
  declaration is instantiated separately on different hosts.

A root script currently allows only `mode = "once"` and supports the same
`interpreter`, `outputs`, `run`, `content`, and `commands` fields as a component
script. It may read `var.<name>`, `local.<name>`, and per-host `target`, but no
component-specific `input.*`. A root script is only a definition: an execution
step exists only when a referencing resource actually changes. Unreferenced or
untriggered definitions do not execute. A stable operation address resembles
`host.router1.script["reload_networkd"]`; its `depends_on` and `triggered_by`
contain all referencing resources without duplicates.

The raw-file form above is appropriate for `[Route]`, `[RoutingPolicyRule]`, and
similar content not yet covered by the structured DSL. Existing structured
`systemd.networkd` resources continue using the provider's host-level reload
aggregation and need no such hook.

Existing component-local script semantics remain unchanged:

A component-local `script "<name>"` appears beside `files`, `services`, and
other domain blocks. A `files.file.on_change` can reference it:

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

`script` fields:

| Field | Required | Default | Description |
| --- | --- | --- | --- |
| `mode` | No | `"once"` | `"once"` or `"each"`. |
| `interpreter` | No | `["/bin/sh", "-eu"]` | Non-empty string list. |
| `outputs` | No | `[]` | Paths to ordinary files generated by the script; each must be absolute. |
| `run` | Exactly one of three | None | A single script-command string. |
| `content` | Exactly one of three | None | Multiline script text. |
| `commands` | Exactly one of three | None | Command matrix such as `[["systemctl", "reload", "app.service"]]`. |

Exactly one of `run`, `content`, and `commands` is required. Component script
fields may read `input.<name>`, `var.<name>`, and `target` from the component
evaluation context. A `host` or `profile` cannot declare `script`, and
`files.file.on_change` remains component-only.

A component script runs only when `files.file.on_change` or networkd
`activation.post_reload` references it; declaring `outputs` does not trigger it.
If no resource in a mounted component references one of its scripts, `validate`,
`plan`, `check`, and `apply` print a warning on stderr:

```text
warning: site.dbf.hcl:2: component.example.script["never"] is never triggered
hint: reference it from files.file.on_change or networkd activation.post_reload
```

The warning appears once per script declaration, regardless of the number of
hosts and mounts, and does not change the exit status. A `global.script.<name>`
reference triggers the root script, not a component script with the same name.
Components that are not mounted and unused root scripts produce no warning.

The current implementation covers DSL parsing, validation, HostSpec
compilation, ResourceGraph/plan operation presentation, apply-time execution,
`once` / `each` triggers, runtime trigger context, and output-file drift
detection. The full script is an internal provider execution payload and never
appears in plan text/JSON/HTML.

With `outputs`, apply records each output-file hash after the script completes.
A later check/plan retriggers the script when an output is missing, becomes a
directory, its hash drifts, or the script declaration changes. `outputs` only
defines the observation boundary for side effects; DebianForm does not directly
write or remove those output files.

Under `mode = "once"`, one script runs once per apply even if several files that
actually changed trigger it. Under `mode = "each"`, it runs once per changed
file. Online plans display a unique operation address for every trigger, such as:

```text
host.app1.components.app.script["reload"].trigger["host.app1.components.app.files.file[\"/etc/app.conf\"]"]
```

The script receives these environment variables:

| Environment variable | Description |
| --- | --- |
| `DBF_SCRIPT_NAME` | Script name. |
| `DBF_COMPONENT_NAME` | Component instance name without a `for_each` key; empty for a host-scoped root script. |
| `DBF_COMPONENT_KEY` | The unquoted `for_each` key; empty without `for_each`. |
| `DBF_TRIGGER_ADDRESS` | Current triggering resource address; always one address in `each` mode. |
| `DBF_TRIGGER_PATH` | Current triggering file path; always one path in `each` mode. |
| `DBF_TRIGGER_ADDRESSES` | Newline-separated addresses that triggered this script in the current run. |
| `DBF_TRIGGER_PATHS` | Newline-separated file paths that triggered this script in the current run. |

Use `mode = "each"` with `DBF_TRIGGER_PATH` when the script must process files
individually. For an ordinary service reload or restart, use the default
`mode = "once"`.

## Complete Example

The following example covers the primary current DSL directives. It is intended
only for local `validate` and `plan --offline` and does not connect to a remote
host.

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
