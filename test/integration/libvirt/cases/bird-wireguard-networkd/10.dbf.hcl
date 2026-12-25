host "cihost" {
  ssh {
    host          = "__DBF_VM_IP__"
    user          = "root"
    identity_file = "${path.module}/id_ed25519"
  }

  state {
    path      = "/var/lib/debianform-integration/networkd-recreate-state.json"
    lock_path = "/var/lock/debianform-integration/networkd-recreate-state.lock"
  }

  platform {
    architecture = "amd64"
    codename     = "__DBF_TARGET_CODENAME__"
  }
}
