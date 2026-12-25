moved {
  from = component.alpha
  to   = component.transport["alpha"]
}

moved {
  from = component.beta
  to   = component.transport["beta"]
}

host "cihost" {
  ssh {
    host          = "__DBF_VM_IP__"
    user          = "root"
    identity_file = "${path.module}/id_ed25519"
  }

  state {
    path      = "/var/lib/debianform-integration/multi-instance-state.json"
    lock_path = "/var/lock/debianform-integration/multi-instance-state.lock"
  }

  component "transport" {
    for_each = toset(["alpha", "beta"])
    source   = component.transport
    inputs   = { tag = each.key }
  }
}
