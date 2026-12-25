package engine

import (
	"encoding/json"
	pathpkg "path"
	"sort"
	"strings"

	"github.com/mofelee/debianform/internal/core/graph"
	corestate "github.com/mofelee/debianform/internal/core/state"
)

// remoteObject identifies what a resource manages on its host, independent of
// the DebianForm address and, for paths, of the resource kind.
type remoteObject struct {
	class string
	id    string
}

const (
	remoteFile       = "file"
	remoteDirectory  = "directory"
	remoteMembership = "user_group_membership"
)

// resourceRemoteObject returns the object that destroying the resource would
// remove. Files and directories are separate classes: replacing one with the
// other at the same path still requires the old object to be removed.
func resourceRemoteObject(kind string, desired map[string]any) (remoteObject, bool) {
	value := func(name string) string { return stringMapValue(desired, name) }
	switch kind {
	case "file", "secret", "systemd_unit", "nftables_file", "networkd_netdev", "networkd_network",
		"apt_source_file", "apt_signing_key", "component_download", "component_binary", "component_file",
		"component_ca_certificate", "component_script_output":
		return pathObject(remoteFile, value("path"))
	case "component_build":
		return pathObject(remoteFile, value("output_path"))
	case "directory", "component_archive":
		return pathObject(remoteDirectory, value("path"))
	case "sysctl":
		if value("key") == "" {
			return remoteObject{}, false
		}
		return pathObject(remoteFile, sysctlPath(value("key")))
	case "kernel_module":
		if value("name") == "" {
			return remoteObject{}, false
		}
		return pathObject(remoteFile, modulePath(value("name")))
	case "package", "group", "user":
		return namedObject(kind, value("name"))
	case "docker_compose_project":
		return namedObject(kind, value("project"))
	case "service":
		unit := value("unit")
		if unit == "" {
			unit = value("name")
		}
		if unit != "" && !strings.Contains(unit, ".") {
			unit += ".service"
		}
		return namedObject(kind, unit)
	case "user_group_membership":
		return membershipObject(value("user"), value("group"))
	case "ssh_authorized_key":
		// Keys are matched by type and body; the comment is not part of the identity.
		keytype, keyblob, err := splitAuthorizedKey(value("key"))
		if err != nil || value("user") == "" {
			return remoteObject{}, false
		}
		return namedObject(kind, strings.Join([]string{value("user"), value("path"), keytype, keyblob}, "\x00"))
	default:
		return remoteObject{}, false
	}
}

func pathObject(class, path string) (remoteObject, bool) {
	if path == "" {
		return remoteObject{}, false
	}
	return remoteObject{class: class, id: pathpkg.Clean(path)}, true
}

func namedObject(class, id string) (remoteObject, bool) {
	return remoteObject{class: class, id: id}, id != ""
}

func membershipObject(user, group string) (remoteObject, bool) {
	return remoteObject{class: remoteMembership, id: user + "\x00" + group}, user != "" && group != ""
}

func desiresRemoteObjectAbsent(node graph.Node) bool {
	return ensureAbsent(node) || node.Kind == "docker_compose_project" && stringDesired(node, "state") == "absent"
}

// addressTransfers describes state records whose address left the configuration
// while another desired resource on the same host still manages the same object.
type addressTransfers struct {
	// successors maps an orphaned address to the desired addresses that keep its object.
	successors map[string][]string
	// priors holds same-kind records, rebased for use as the prior of a new address.
	priors map[string]*corestate.Resource
	// ownership is the ownership a desired address inherits.
	ownership map[string]string
	// from names the record a desired address inherits from.
	from map[string]string
}

func newAddressTransfers() addressTransfers {
	return addressTransfers{
		successors: map[string][]string{},
		priors:     map[string]*corestate.Resource{},
		ownership:  map[string]string{},
		from:       map[string]string{},
	}
}

func (t addressTransfers) resolveHost(st corestate.State, nodes []graph.Node) {
	desired := make(map[string]struct{}, len(nodes))
	managers := map[remoteObject][]graph.Node{}
	for _, node := range nodes {
		desired[node.Address] = struct{}{}
		if desiresRemoteObjectAbsent(node) {
			continue
		}
		if object, ok := resourceRemoteObject(node.Kind, node.Desired); ok {
			managers[object] = append(managers[object], node)
		}
		if node.Kind == "user" {
			for _, group := range append(stringListDesired(node, "groups"), stringDesired(node, "group")) {
				if object, ok := membershipObject(stringDesired(node, "name"), group); ok {
					managers[object] = append(managers[object], node)
				}
			}
		}
	}

	orphans := make([]string, 0)
	for address := range st.Resources {
		if _, ok := desired[address]; !ok {
			orphans = append(orphans, address)
		}
	}
	sort.Strings(orphans)

	candidates := map[string][]string{}
	for _, address := range orphans {
		prior := st.Resources[address]
		object, ok := resourceRemoteObject(prior.Kind, prior.Desired)
		if !ok {
			continue
		}
		for _, node := range managers[object] {
			t.successors[address] = append(t.successors[address], node.Address)
			// A user that covers a group membership keeps the membership, but
			// must not inherit ownership of the account from it.
			if primary, _ := resourceRemoteObject(node.Kind, node.Desired); primary == object {
				candidates[node.Address] = append(candidates[node.Address], address)
			}
		}
	}
	for _, node := range nodes {
		if len(candidates[node.Address]) > 0 {
			t.inherit(st, node, candidates[node.Address])
		}
	}
}

// inherit picks the record a desired resource takes over. A same-kind record
// wins over another kind, then a managed record over an adopted one.
func (t addressTransfers) inherit(st corestate.State, node graph.Node, candidates []string) {
	best := ""
	bestRank := 0
	managed := false
	for _, address := range candidates {
		prior := st.Resources[address]
		sameKind := prior.Kind == node.Kind
		if !sameKind && forgetOrphan(prior) {
			// The old record never implied removal, so it cannot grant it.
			continue
		}
		rank := 1
		if sameKind {
			rank += 2
		}
		if ownership(&prior) != "adopted" {
			rank++
			managed = true
		}
		if rank > bestRank {
			best, bestRank = address, rank
		}
	}
	if best == "" {
		return
	}
	source := st.Resources[best]
	inherited := ownership(&source)
	if managed {
		inherited = "managed"
	}
	if current, exists := st.Resources[node.Address]; exists {
		if ownership(&current) == "adopted" && managed {
			t.ownership[node.Address] = inherited
			t.from[node.Address] = best
		}
		return
	}
	t.ownership[node.Address] = inherited
	t.from[node.Address] = best
	if source.Kind == node.Kind {
		prior := rebaseTransferredResource(source, node)
		prior.Ownership = inherited
		t.priors[node.Address] = &prior
	}
}

// rebaseTransferredResource re-keys graph-derived digests when the desired
// values differ from the old record only by the owning component.
func rebaseTransferredResource(resource corestate.Resource, node graph.Node) corestate.Resource {
	oldDigest := resource.DesiredDigest
	resource.Desired = cloneMap(resource.Desired)
	resource.Observed = cloneMap(resource.Observed)
	resource.Lifecycle = cloneLifecycle(resource.Lifecycle)
	resource.DependsOn = append([]string(nil), resource.DependsOn...)
	if !sameDesiredExceptComponent(resource.Desired, node.Desired) {
		return resource
	}
	resource.Desired = corestate.SanitizeDesired(node.Desired)
	resource.DesiredDigest = corestate.DesiredDigest(node.Desired)
	for _, key := range []string{"desired_digest", changeActionDigestObservedField} {
		if digest, ok := resource.Observed[key].(string); ok && digest == oldDigest {
			resource.Observed[key] = resource.DesiredDigest
		}
	}
	return resource
}

func sameDesiredExceptComponent(prior, desired map[string]any) bool {
	left, leftOK := comparableDesired(prior)
	right, rightOK := comparableDesired(desired)
	return leftOK && rightOK && left == right
}

// comparableDesired normalizes through JSON because values read back from state
// no longer have the Go types, and therefore the digest, of the graph values.
func comparableDesired(desired map[string]any) (string, bool) {
	sanitized := corestate.SanitizeDesired(desired)
	delete(sanitized, "component")
	data, err := json.Marshal(sanitized)
	if err != nil {
		return "", false
	}
	var normalized any
	if err := json.Unmarshal(data, &normalized); err != nil {
		return "", false
	}
	return corestate.Digest(normalized), true
}

// applyTo adjusts a provider plan so the inherited record is persisted at the
// new address even when the remote object needs no change.
func (t addressTransfers) applyTo(node graph.Node, plan ProviderPlan) ProviderPlan {
	inherited, ok := t.ownership[node.Address]
	if !ok {
		return plan
	}
	plan.Ownership = inherited
	if plan.Action == ActionNoOp {
		plan.Action = ActionAdopt
		plan.Observed = completeChangeActionOnAdopt(node, nil, plan.Observed)
	}
	if plan.Action == ActionAdopt {
		plan.Summary = "transfer " + node.Kind + " " + identity(node) + " from " + t.from[node.Address]
	}
	return plan
}
