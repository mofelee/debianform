package graph

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/mofelee/debianform/internal/core/ir"
)

// networkdRecreateTimeoutSeconds bounds the wait for each recreated link.
const networkdRecreateTimeoutSeconds = 30

const networkdRecreateSegment = ".systemd.networkd.recreate["

// IsNetworkdRecreateAddress reports whether an operation address, possibly
// read back from state, belongs to a link recreation.
func IsNetworkdRecreateAddress(address string) bool {
	return strings.Contains(address, networkdRecreateSegment)
}

// NetworkdOperation is the role of an operation in a host's networkd
// activation chain. Exactly one of Reload, Recreate and Reconfigure is set.
type NetworkdOperation struct {
	Reload bool
	// Recreate is the link that the reload deletes and this operation waits for.
	Recreate string
	// Reconfigure is the link passed to networkctl reconfigure.
	Reconfigure string

	// deleteLinks are the links of absent netdevs.
	deleteLinks []string
}

// NetworkdRecreatedLinks returns the links, per host, that the given active
// operations recreate, in operation order.
func NetworkdRecreatedLinks(operations []Operation) map[string][]string {
	links := map[string][]string{}
	for _, operation := range operations {
		if operation.Networkd != nil && operation.Networkd.Recreate != "" {
			links[operation.Host] = append(links[operation.Host], operation.Networkd.Recreate)
		}
	}
	for host := range links {
		slices.Sort(links[host])
	}
	return links
}

// WithRecreatedNetworkdLinks adapts an active operation to the links its host
// recreates in the same plan. It returns false for a reconfigure of such a
// link: networkd configures a new link from scratch, so it has nothing to add.
func (operation Operation) WithRecreatedNetworkdLinks(links []string) (Operation, bool) {
	if operation.Networkd == nil || len(links) == 0 {
		return operation, true
	}
	if operation.Networkd.Reload {
		names := strings.Join(links, ", ")
		operation.Summary = "delete links " + names + " and reload systemd-networkd to recreate them, interrupting their traffic"
		if len(links) == 1 {
			operation.Summary = "delete link " + names + " and reload systemd-networkd to recreate it, interrupting its traffic"
		}
		operation.CommandPreview = networkdRecreateCommand(links, operation.Networkd.deleteLinks)
		return operation, true
	}
	return operation, !slices.Contains(links, operation.Networkd.Reconfigure)
}

// appendNetworkdRecreateOperations adds one wait per link. The links are
// deleted by the reload operation itself: a separate remote call could be lost
// when the SSH connection uses a deleted link, leaving the host without it.
func appendNetworkdRecreateOperations(host, reloadAddress string, triggers map[string][]string, source ir.SourceRef, operations *[]Operation) []string {
	addresses := make([]string, 0, len(triggers))
	for _, name := range sortedKeys(triggers) {
		address := "host." + host + networkdRecreateSegment + strconv.Quote(name) + "]"
		*operations = append(*operations, Operation{
			Host:           host,
			Address:        address,
			Action:         "run",
			Summary:        fmt.Sprintf("wait up to %ds for networkd to recreate link %s", networkdRecreateTimeoutSeconds, name),
			DependsOn:      dedupeStrings(append([]string{reloadAddress}, addresses...)),
			TriggeredBy:    dedupeStrings(triggers[name]),
			CommandPreview: networkdWaitLinkCommand(name),
			Networkd:       &NetworkdOperation{Recreate: name},
			Source:         source,
		})
		addresses = append(addresses, address)
	}
	return addresses
}

// networkdRecreateCommand deletes the links before one reload. networkd ignores
// a changed netdev during a reload while it still tracks the old link, so the
// script waits until networkd has dropped the link's state file. The reload
// always runs, even if a link could not be deleted, to restore the others.
func networkdRecreateCommand(links, deleteLinks []string) string {
	quoted := make([]string, 0, len(links))
	for _, name := range links {
		quoted = append(quoted, shellQuoteGraph(name))
	}
	lines := []string{
		"set -eu",
		"trap '' HUP",
		"systemctl start systemd-networkd.service",
		"deleted=''",
		"failed=''",
		"for link in " + strings.Join(quoted, " ") + "; do",
		"  info=\"$(ip -o link show dev \"$link\" 2>/dev/null)\" || continue",
		"  if ip link delete dev \"$link\"; then",
		"    deleted=\"$deleted ${info%%:*}\"",
		"  else",
		"    failed=\"$failed $link\"",
		"  fi",
		"done",
		"tries=0",
		"for index in $deleted; do",
		"  while [ -e \"/run/systemd/netif/links/$index\" ] && [ \"$tries\" -lt 50 ]; do",
		"    tries=$((tries + 1))",
		"    sleep 0.1",
		"  done",
		"done",
		"networkctl reload",
	}
	for _, name := range dedupeStrings(deleteLinks) {
		if name != "" && !slices.Contains(links, name) {
			lines = append(lines, "ip link delete "+shellQuoteGraph(name)+" 2>/dev/null || true")
		}
	}
	lines = append(lines,
		"if [ -n \"$failed\" ]; then",
		"  echo \"could not delete links for recreation:$failed\" >&2",
		"  exit 1",
		"fi",
	)
	return strings.Join(lines, "\n")
}

func networkdWaitLinkCommand(name string) string {
	quoted := shellQuoteGraph(name)
	return strings.Join([]string{
		"set -eu",
		"tries=0",
		"until ip link show dev " + quoted + " >/dev/null 2>&1; do",
		fmt.Sprintf("  if [ \"$tries\" -ge %d ]; then", networkdRecreateTimeoutSeconds),
		fmt.Sprintf("    echo \"networkd did not recreate link \"%s\" within %ds\" >&2", quoted, networkdRecreateTimeoutSeconds),
		"    exit 1",
		"  fi",
		"  tries=$((tries + 1))",
		"  sleep 1",
		"done",
	}, "\n")
}
