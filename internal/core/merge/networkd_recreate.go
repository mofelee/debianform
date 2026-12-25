package merge

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mofelee/debianform/internal/core/ir"
	"github.com/mofelee/debianform/internal/core/parser"
)

// maxInterfaceNameLength is the kernel's IFNAMSIZ without the terminating NUL.
const maxInterfaceNameLength = 15

// validateNetworkdRecreate accepts only links that the netdev itself creates,
// so apply can never delete an unrelated interface, and only kinds that
// networkd creates again on reload.
func validateNetworkdRecreate(item parser.Value, activation *ir.NetworkdActivationSpec, content string) error {
	if activation == nil || len(activation.Recreate) == 0 {
		return nil
	}
	recreate := item.Map["activation"].Map["recreate"]
	kind := unitContentValue(content, "NetDev", "Kind")
	if networkdNeedsUnderlyingLink(kind, content) {
		return fmt.Errorf("%s:%d:%s: networkd activation.recreate does not support kind %q: networkd creates it through its underlying link, not on reload", recreate.Source.File, recreate.Source.Line, recreate.Source.Path, kind)
	}
	owned := []string{unitContentValue(content, "NetDev", "Name")}
	if kind == "veth" || kind == "vxcan" {
		if peer := unitContentValue(content, "Peer", "Name"); peer != "" {
			owned = append(owned, peer)
		}
	}
	for i, name := range activation.Recreate {
		source := recreate.List[i].Source
		if !validInterfaceName(name) {
			return fmt.Errorf("%s:%d:%s: networkd activation.recreate entry %q is not a valid interface name", source.File, source.Line, source.Path, name)
		}
		if !slices.Contains(owned, name) {
			return fmt.Errorf("%s:%d:%s: networkd activation.recreate entry %q is not created by this netdev, which owns %s", source.File, source.Line, source.Path, name, strings.Join(owned, ", "))
		}
	}
	return nil
}

func validInterfaceName(name string) bool {
	return name != "" && name != "." && name != ".." && len(name) <= maxInterfaceNameLength &&
		!strings.ContainsAny(name, "/: \t\n\r\v\f\x00")
}

// networkdNeedsUnderlyingLink mirrors systemd's stacked netdevs. Tunnel kinds
// are created on their own only with Independent=yes.
func networkdNeedsUnderlyingLink(kind, content string) bool {
	section := ""
	switch kind {
	case "ipoib", "ipvlan", "ipvtap", "macsec", "macvlan", "macvtap", "vlan":
		return true
	case "erspan", "gre", "gretap", "ip6gre", "ip6gretap", "ip6tnl", "ipip", "sit", "vti", "vti6":
		section = "Tunnel"
	case "vxlan":
		section = "VXLAN"
	case "xfrm":
		section = "Xfrm"
	default:
		return false
	}
	switch strings.ToLower(unitContentValue(content, section, "Independent")) {
	case "1", "yes", "y", "true", "t", "on":
		return false
	default:
		return true
	}
}

// unitContentValue returns the last value of a key, as systemd resolves it.
func unitContentValue(content, section, key string) string {
	current := ""
	found := ""
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			current = line[1 : len(line)-1]
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		if ok && current == section && strings.TrimSpace(name) == key {
			found = strings.TrimSpace(value)
		}
	}
	return found
}
