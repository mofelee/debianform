---
name: debianform
description: Write, review, and operate DebianForm configurations with the dbf CLI. Use when working with .dbf.hcl or .dbfvars files, running dbf validate/plan/apply/check, or declaratively managing Debian or Ubuntu hosts (files, packages, APT, users, systemd, nftables, Docker, Compose) over SSH.
---

# DebianForm

DebianForm (`dbf`) manages Debian and selected Ubuntu hosts declaratively. Configuration lives in
`*.dbf.hcl` files. `dbf` runs on the control machine, connects over SSH as root, and stores state and
locks on each managed host.

The syntax looks like Terraform, but it is a different language. There are no `resource`, `provider`,
`module`, `data`, or `output` blocks, and no `count`. `for_each` works only on explicit component
mounts. Use only the blocks and functions described here or in the DSL reference.

## Safety rules

1. `validate`, `plan --offline`, and `inspect` are local and read-only. `fmt` rewrites files in place.
   Online `plan` and `check` connect to real hosts but do not change managed resources.
2. `apply` changes real hosts as root. Run it only when the user asked for it and has seen the online
   plan. Limit it with `--host name` when only one host is in scope.
3. `apply` prompts for `yes` on stdin. `--auto-approve` skips every prompt, including the second one
   shown when the locked plan differs from the preview. Use it, or pipe in `yes`, only with the
   user's explicit approval.
4. Point out every delete, destroy, or replace in a plan before applying. Removing a block from the
   configuration can destroy the remote object; it does not simply stop managing it.
5. Take extra care with changes to SSH, networkd, or nftables: they can cut off access to the host.
   networkd `activation { recreate = [...] }` deletes and recreates links, which interrupts traffic.
   Keep the SSH port open in any default-drop ruleset.
6. Never write real secrets into `.dbf.hcl` files or commit them. See Secrets below.
7. Never delete remote state or lock files to get past an error. See Troubleshooting below.

## Workflow

```bash
dbf fmt                  # format in place
dbf validate             # parse, merge, and validate locally
dbf plan --offline       # preview locally, without SSH
dbf plan                 # compare with the real hosts over SSH
dbf apply                # preview, approve, lock, re-plan, execute
dbf plan                 # should now report no changes
dbf check                # exits nonzero when a host has drifted
```

After editing configuration, always run `dbf validate` and then `dbf plan --offline`. Fix errors from
their source locations rather than guessing at syntax.

- Without `-f`, `dbf` loads every `*.dbf.hcl` file in the current directory. `-f path` is repeatable
  and accepts files or directories; directories are not read recursively.
- Put flags after the subcommand: `dbf plan -f site.dbf.hcl --host web1`.
- `dbf plan --html plan.html` writes a report for people to review.
- `dbf component inspect name` and `dbf variable inspect` print inputs as JSON.
- `dbf help` lists the options supported by the installed version.

## Running dbf as an agent

- Nothing except `apply` is interactive. `apply` without `--auto-approve` waits for `yes` on stdin, and
  `apply --debug` opens an interactive debugger.
- Results go to stdout. Progress, warnings, and `dbf: ...` errors go to stderr.
- Exit code 0 means success and 1 means any failure. `plan` exits 0 even when there are changes, so read
  its summary. `check` exits 1 both for drift (`remote state does not match configuration`) and for real
  errors, so read stderr.
- Color is off when output is not a terminal; `--color never` forces it off.
- To inspect a plan in code, use `dbf plan --format json`:
  - `summary`: counts `move`, `create`, `update`, `delete`, `no_op`, and `operations`.
  - `changes[]`: `host`, `address`, `action`, `summary`, `source.file`, `source.line`, and `diff`.
    Deletions can also have `delete_behavior`, `delete_risk`, and `delete_notes`.
  - `operations[]`: commands such as reloads and scripts that apply would run.

  ```bash
  dbf plan --format json | jq '.summary, (.changes[] | {address, action, delete_risk})'
  ```
- `apply` can take many minutes. Give it a long timeout or run it in the background; do not kill it
  partway through.
- Before editing, read the existing `*.dbf.hcl` files and follow their structure. Files in one
  directory are loaded together, so profiles and components may be defined in another file.

## Configuration model

| Top-level block | Purpose |
| --- | --- |
| `host "name"` | A managed machine; the unit of plan, apply, and check. |
| `profile "name"` | Reusable host fragment without parameters, used through `imports = [profile.name]`. |
| `component "name"` | Reusable unit with typed `input` blocks, mounted on a host or profile. |
| `variable "name"` | External value, read as `var.name`. |
| `locals` | Shared values, read as `local.name`. |
| `script "name"` | Root script that component files can trigger through `on_change`. |
| `moved` | Migrates state when a component instance is renamed. |

Names must be HCL identifiers, so an FQDN or IP address is not a valid host label. By default
`host "web1"` connects with `ssh web1`; keep connection details in `~/.ssh/config`, or set `ssh.host`.
Only root connections are supported; there is no sudo.

Imported profiles merge first and the host overlays them: maps merge recursively, lists append without
duplicates, and scalars are replaced. Use `force(list)` to replace a list, `before(list)` or
`after(list)` to control order, and `unset()` to drop a map or object key.

## Example: profile and host

```hcl
profile "base" {
  packages {
    install = ["ca-certificates", "curl"]
  }

  kernel {
    modules = ["tcp_bbr"]
    sysctl = {
      "net.ipv4.tcp_congestion_control" = "bbr"
    }
  }
}

host "web1" {
  imports = [profile.base]

  platform {
    distribution = "debian"
    version      = "13"
    architecture = "amd64"
    codename     = "trixie"
  }

  groups {
    group "deploy" {}
  }

  users {
    user "deploy" {
      group = "deploy"
      home  = "/home/deploy"
      shell = "/bin/bash"
    }
  }

  directories {
    directory "/etc/app" {
      mode = "0755"
    }
  }

  files {
    file "/etc/app/config.json" {
      group = "deploy"
      mode  = "0640"
      content = jsonencode({
        listen = "127.0.0.1:8080"
      })
    }
  }
}
```

Online commands discover `platform` automatically, so it can usually be omitted. Declare it when an
offline plan needs it. A declared value that does not match the real host is an error.

## Example: component with a service

```hcl
component "app" {
  input "listen_addr" {
    type    = string
    default = "127.0.0.1:8080"
  }

  script "restart" {
    commands = [["systemctl", "try-restart", "app.service"]]
  }

  files {
    file "/etc/app.env" {
      content   = "LISTEN_ADDR=${input.listen_addr}\n"
      on_change = script.restart
    }
  }

  systemd {
    service_unit "app" {
      description   = "Example app"
      run           = ["/usr/bin/python3", "-m", "http.server", "8080"]
      restart       = "on-failure"
      change_action = "restart"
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
  component "app" {
    source = component.app
    inputs = {
      listen_addr = "0.0.0.0:8080"
    }
  }
}
```

`components = [component.app]` is the shorthand for mounting a component with default inputs.

Every component script must be referenced by `on_change` or by networkd `activation.post_reload`;
otherwise it never runs and `dbf` prints a warning.

Renaming a mounted instance changes its resource addresses. Add a `moved` block with
`from = component.old` and `to = component.new` to keep state, and leave it in place until every
affected host has been applied. A `for_each` instance is written `component.link["a"]`.

## Example: repeated and inherited mounts

```hcl
locals {
  links = {
    a = { port = 51820 }
    b = { port = 51821 }
  }
}

component "link" {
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

component "agent" {
  input "listen_addr" {
    type    = string
    default = "127.0.0.1:9100"
  }

  files {
    file "/etc/agent.conf" {
      content = "listen=${input.listen_addr}\n"
    }
  }
}

profile "monitored" {
  component "agent" {
    source = component.agent
  }
}

host "router1" {
  imports = [profile.monitored]

  # No source: override one input of the inherited mount.
  component "agent" {
    inputs = {
      listen_addr = "192.0.2.10:9100"
    }
  }

  # One instance per key, such as component.link["a"].
  component "link" {
    for_each = local.links
    source   = component.link
    inputs = {
      name = each.key
      port = each.value.port
    }
  }
}
```

- `for_each` accepts a map, an object, or a set of strings. Include `each.key` in names and paths so
  that instances do not manage the same object. Keys cannot be sensitive.
- To replace an inherited mount, use `source = force(component.other)`. To remove it, use
  `source = unset()`. A different `source` without `force()` is an error.

## Domain blocks

| Block | Allowed in | Main contents |
| --- | --- | --- |
| `packages` | host, profile, component | `install = [...]`, or `package "name" {}` |
| `apt` | host, profile, component | `repository "name" {}`, `source_file "label" {}` |
| `files` | host, profile, component | `file "/path" {}` with exactly one of `content` or `source` |
| `directories` | host, profile, component | `directory "/path" {}` |
| `groups`, `users` | host, profile, component | `group "name" {}`, `user "name" {}` with `ssh_authorized_keys` |
| `systemd` | host, profile, component | `unit`, `service_unit`, `timer`, `networkd`, `resolved`, `journald` |
| `services` | host, profile, component | `service "name" {}` with `enabled` and `state` |
| `kernel` | host, profile | `modules`, `sysctl` |
| `nftables` | host, profile | `enable`, `main {}`, `file "label" {}` |
| `ssh`, `state`, `staging` | host, profile | Connection, state path, and staging overrides |
| `assert` | host, profile | `condition` over `self`, and `message` |
| `system` | host; profile without `hostname` | `hostname`, `timezone`, `locale` |
| `platform` | host | Expected platform facts |
| `docker` | host | `enable`, `users`, `package`, `daemon`, `compose "name" {}` |

- File modes are quoted four-digit octal strings such as `"0644"`.
- `ensure = "absent"` explicitly deletes a file, directory, user, or similar resource.
- `lifecycle { prevent_destroy = true }` blocks deletion of critical resources.
- `depends_on` on a labeled `package`, `file`, or `service` adds ordering only, for example
  `depends_on = [package.nginx, file["/etc/app.env"]]`. It does not trigger anything. Packages from
  the `install` list cannot be referenced.
- `on_change` works only on `files.file` inside a component.
- Components that install software declare `type`, `source` with `url` and `sha256`, and `install`.
  Take checksums from the publisher or compute them from the real file; never invent one.
- Expression functions are `file`, `templatefile`, `jsonencode`, `toset`, `merge`, `concat`, `length`,
  `contains`, `keys`, `values`, `flatten`, `distinct`, `sort`, `join`, `split`, `format`, `replace`,
  `trimspace`, `cidrhost`, `cidrnetmask`, and `cidrsubnet`. `validation` conditions also have
  `startswith`, `endswith`, `alltrue`, `anytrue`, `regex`, `can`, `tostring`, `tonumber`, and `tobool`,
  but not `file`, `templatefile`, or `jsonencode`. `assert` supports only `contains`.

## Field reference

Unknown fields are rejected, so use only names listed here or in the DSL reference. Unless noted,
resources that write a file accept `owner`, `group`, `mode`, and `ensure`, and take exactly one of
`content` or `source` (a local path relative to the configuration file).

| Resource | Fields |
| --- | --- |
| `files.file` | `path` (defaults to the label), `content`, `source`, `content_version`, `owner`, `group`, `mode`, `ensure`, `sensitive`, `depends_on`, `on_change` |
| `directories.directory` | `path` (defaults to the label), `owner`, `group`, `mode`, `ensure` |
| `packages.package` | `repositories`, `conffile_policy` (`keep`, `replace`, `error`), `depends_on` |
| `apt.repository` | `uris`, `suites`, `components`, `architectures`, `ensure`, `signing_key { url, content, sha256, path }` |
| `apt.source_file` | `path`, `content`, `source`, `owner`, `group`, `mode`, `ensure`, `on_destroy` (`keep`, `restore`) |
| `groups.group` | `gid`, `system`, `ensure` |
| `users.user` | `uid`, `home`, `shell`, `group`, `groups`, `system`, `ssh_authorized_keys`, `ensure` |
| `services.service` | `name`, `package`, `enabled`, `state` (`running`, `stopped`, `restarted`, `reloaded`), `depends_on` |
| `systemd.unit` | `name`, `content`, `source`, `owner`, `group`, `mode`, `ensure`; the label includes the suffix |
| `systemd.service_unit` | `description`, `run`, `type`, `user`, `group`, `working_dir`, `environment`, `restart`, `restart_delay`, `wants`, `after`, `wanted_by`, `stdout`, `stderr`, `service_config`, `change_action` (`restart`, `reload`, `try-restart`), `name`, `content`, `source`, `owner`, `file_group`, `mode`, `ensure` |
| `systemd.timer` | `description`, `timer`, `install`, `wanted_by`, `enable`, `state`, `owner`, `file_group`, `mode`, `ensure` |
| `systemd.resolved` | `enable`, `state`, `resolve`, `owner`, `file_group`, `mode`, `ensure` |
| `systemd.journald` | `state`, `journal`, `owner`, `file_group`, `mode`, `ensure` |
| `nftables.main`, `nftables.file` | `path`, `content`, `source`, `owner`, `group`, `mode`, `ensure`, `sensitive`, `validate`, `activate` |
| `docker.compose` | `enable`, `state` (`running`, `stopped`, `absent`), `directory`, `project`, `pull`, `recreate`, `remove_orphans`, `after`, `wanted_by`, `file {}`, `env_file "label" {}`, `service {}` |
| `variable` | `type`, `default`, `description`, `nullable`, `sensitive`, `ephemeral`, `deprecated`, `validation { condition, error_message }` |
| Component `input` | Same as `variable`, without `ephemeral` |
| `script` | `mode` (`once`, `each`), `interpreter`, `outputs`, and exactly one of `run`, `content`, or `commands` |

Services use `enabled`, while timers, resolved, nftables, and Docker use `enable`. In `service_unit`,
`user` and `group` set the process identity; `owner` and `file_group` set ownership of the unit file.

### APT, nftables, and timer

```hcl
host "edge1" {
  apt {
    repository "example" {
      uris       = ["https://apt.example.com/debian"]
      suites     = ["trixie"]
      components = ["main"]

      signing_key {
        url    = "https://apt.example.com/key.asc"
        sha256 = "0000000000000000000000000000000000000000000000000000000000000000" # replace with the real digest
      }
    }
  }

  packages {
    install = ["nftables"]

    package "example-tool" {
      repositories = ["example"]
    }
  }

  nftables {
    enable = true

    main {
      content = <<-NFT
        flush ruleset

        table inet filter {
          chain input {
            type filter hook input priority 0; policy drop;
            ct state established,related accept
            iifname "lo" accept
            meta l4proto { icmp, ipv6-icmp } accept
            tcp dport 22 accept
          }
        }
      NFT
    }
  }

  systemd {
    service_unit "cleanup" {
      type      = "oneshot"
      run       = ["/usr/bin/find", "/var/tmp/app", "-mtime", "+7", "-delete"]
      wanted_by = []
    }

    timer "cleanup" {
      enable = true
      state  = "running"
      timer = {
        OnCalendar = "daily"
        Persistent = true
      }
    }
  }
}
```

### Docker Compose

```hcl
host "compose1" {
  platform {
    distribution = "debian"
    version      = "13"
    architecture = "amd64"
    codename     = "trixie"
  }

  docker {
    enable = true

    compose "web" {
      directory = "/opt/web"

      file {
        path    = "/opt/web/compose.yaml"
        content = <<-YAML
          services:
            web:
              image: nginx:1.27-alpine
              ports:
                - "8080:80"
        YAML
      }
    }
  }
}
```

### Component that installs a binary

```hcl
component "tool" {
  type    = "binary" # or archive, file, ca_certificate, source
  version = "1.0.0"

  source "amd64" {
    url    = "https://example.com/tool-1.0.0-linux-amd64.tar.gz"
    sha256 = "0000000000000000000000000000000000000000000000000000000000000000" # replace with the real digest
  }

  extract {
    include = "tool"
  }

  install {
    path = "/usr/local/bin/tool"
  }
}

host "tool1" {
  components = [component.tool]

  platform {
    architecture = "amd64"
    codename     = "trixie"
  }
}
```

## Secrets

Declare secrets as sensitive variables. Adding `ephemeral = true` keeps the value out of state, and
`content_version` then tells DebianForm when the content has changed.

```hcl
variable "app_token" {
  type      = string
  sensitive = true
  ephemeral = true
}

variable "app_token_version" {
  type    = string
  default = "v1"
}

host "secret1" {
  files {
    file "/etc/app.token" {
      mode            = "0600"
      content         = var.app_token
      content_version = var.app_token_version
    }
  }
}
```

Supply the value at run time, and change the version whenever the secret changes:

```bash
dbf plan -var app_token=@/path/to/token     # from a file
dbf plan -var app_token=env:APP_TOKEN       # from an environment variable
DBF_VAR_app_token="$APP_TOKEN" dbf plan     # DBF_VAR_<name>
```

Plans redact sensitive values. `dbf apply --debug` is an interactive SSH debugger that can print
secrets; do not use it unattended or share its output.

## Troubleshooting

- **Apply failed partway:** keep the state. Fix the cause, run `dbf plan`, then apply again.
- **Timed out waiting for a state lock:** another apply may be running. Retry with
  `--lock-timeout 10m`; expired leases are taken over automatically. Remove a lock manually only when
  the user has confirmed that no apply is running.
- **Offline plan lacks platform facts:** declare the full `platform` block, or run an online plan.
- **`check` exits nonzero:** either the host has drifted or the command failed; read the output. To
  repair drift, review `dbf plan` and then apply.
- **SSH fails:** confirm that `ssh <host> id -u` prints `0`.

## Reference

Documentation: <https://github.com/mofelee/debianform/tree/main/docs>. Start with `dsl-reference.md`
for every field and default, `cli.md` for options, and `operations-runbook.md` for recovery. Runnable
configurations are in the repository's `examples/` directory. `dbf skill` prints this document for the
installed version. The main branch may be newer than the
installed version; `dbf version` shows which release is in use.
