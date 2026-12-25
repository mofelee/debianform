package graph

import (
	"fmt"
	"strconv"

	"github.com/mofelee/debianform/internal/core/ir"
)

type networkdPostReloadGroup struct {
	Component     string
	Name          string
	DeclarationID string
	Source        ir.SourceRef
	Triggers      []string
}

type networkdActivationTriggers struct {
	Recreate    map[string][]string
	Reconfigure map[string][]string
	PostReload  map[string]*networkdPostReloadGroup
}

func newNetworkdActivationTriggers() networkdActivationTriggers {
	return networkdActivationTriggers{
		Recreate:    map[string][]string{},
		Reconfigure: map[string][]string{},
		PostReload:  map[string]*networkdPostReloadGroup{},
	}
}

func (t networkdActivationTriggers) collect(activation *ir.NetworkdActivationSpec, address, component, ensure string) error {
	if activation == nil {
		return nil
	}
	if ensure != "absent" {
		// The reload already removes the link of an absent netdev for good.
		for _, name := range activation.Recreate {
			t.Recreate[name] = append(t.Recreate[name], address)
		}
	}
	for _, name := range activation.Reconfigure {
		t.Reconfigure[name] = append(t.Reconfigure[name], address)
	}
	ref := activation.PostReload
	if ref == nil {
		return nil
	}
	if ref.DeclarationID == "" {
		return fmt.Errorf("%s has unresolved networkd post_reload reference %q", address, ref.Name)
	}
	key := ref.Scope + ":" + ref.DeclarationID
	if ref.Scope == "component" {
		key = component + ":" + key
	}
	groupComponent := component
	if ref.Scope == "root" {
		groupComponent = ""
	}
	group, exists := t.PostReload[key]
	if !exists {
		group = &networkdPostReloadGroup{
			Component:     groupComponent,
			Name:          ref.Name,
			DeclarationID: ref.DeclarationID,
			Source:        ref.Source,
		}
		t.PostReload[key] = group
	}
	group.Triggers = append(group.Triggers, address)
	return nil
}

func appendNetworkdReconfigureOperations(host string, after []string, triggers map[string][]string, source ir.SourceRef, operations *[]Operation) []string {
	addresses := make([]string, 0, len(triggers))
	for _, name := range sortedKeys(triggers) {
		address := fmt.Sprintf("host.%s.systemd.networkd.reconfigure[%s]", host, strconv.Quote(name))
		dependencies := append(append([]string(nil), after...), addresses...)
		*operations = append(*operations, Operation{
			Host:           host,
			Address:        address,
			Action:         "run",
			Summary:        "reconfigure networkd interface " + name,
			DependsOn:      dedupeStrings(dependencies),
			TriggeredBy:    dedupeStrings(triggers[name]),
			CommandPreview: "networkctl reconfigure " + shellQuoteGraph(name),
			Networkd:       &NetworkdOperation{Reconfigure: name},
			Source:         source,
		})
		addresses = append(addresses, address)
	}
	return addresses
}

func appendNetworkdPostReloadOperations(host ir.HostSpec, groups map[string]*networkdPostReloadGroup, after []string, operations *[]Operation) error {
	previous := []string{}
	for _, key := range sortedKeys(groups) {
		group := groups[key]
		script, component, address, err := networkdPostReloadScript(host, group)
		if err != nil {
			return err
		}
		index := operationIndex(*operations, address)
		if index >= 0 {
			op := (*operations)[index]
			op.TriggeredBy = dedupeStrings(append(op.TriggeredBy, group.Triggers...))
			op.DependsOn = dedupeStrings(append(op.DependsOn, append(after, previous...)...))
			(*operations)[index] = op
			previous = append(previous, address)
			continue
		}
		dependencies := append(append([]string(nil), after...), previous...)
		dependencies = append(dependencies, group.Triggers...)
		*operations = append(*operations, Operation{
			Host:           host.Name,
			Address:        address,
			Action:         "run",
			Summary:        "run networkd post-reload script " + group.Name,
			Sensitive:      script.Sensitive,
			DependsOn:      dedupeStrings(dependencies),
			TriggeredBy:    dedupeStrings(group.Triggers),
			CommandPreview: "script " + group.Name + " (once)",
			ScriptPayload: &ScriptPayload{
				Name:           script.Name,
				ComponentName:  group.Component,
				ComponentMount: component.Mount,
				ComponentKey:   component.InstanceKey,
				Mode:           "once",
				Kind:           scriptPayloadKind(script),
				Interpreter:    append([]string(nil), script.Interpreter...),
				Run:            script.Run,
				Content:        script.Content,
				Commands:       cloneCommandMatrix(script.Commands),
			},
			Source: script.Source,
		})
		previous = append(previous, address)
	}
	return nil
}

func networkdPostReloadScript(host ir.HostSpec, group *networkdPostReloadGroup) (ir.ComponentScriptSpec, ir.ComponentInstanceSpec, string, error) {
	if group.Component == "" {
		script, ok := host.Scripts[group.Name]
		if !ok || script.DeclarationID != group.DeclarationID {
			return ir.ComponentScriptSpec{}, ir.ComponentInstanceSpec{}, "", fmt.Errorf("host %s networkd post_reload %q has no matching declaration %q", host.Name, group.Name, group.DeclarationID)
		}
		return script, ir.ComponentInstanceSpec{}, fmt.Sprintf("host.%s.script[%s]", host.Name, strconv.Quote(group.Name)), nil
	}
	for _, component := range host.Components {
		if component.Name != group.Component {
			continue
		}
		script, ok := component.Scripts[group.Name]
		if !ok || script.DeclarationID != group.DeclarationID {
			break
		}
		address := fmt.Sprintf("host.%s.components.%s.script[%s]", host.Name, component.Name, strconv.Quote(group.Name))
		return script, component, address, nil
	}
	return ir.ComponentScriptSpec{}, ir.ComponentInstanceSpec{}, "", fmt.Errorf("host %s component %s networkd post_reload %q has no matching declaration %q", host.Name, group.Component, group.Name, group.DeclarationID)
}

func operationIndex(operations []Operation, address string) int {
	for i := range operations {
		if operations[i].Address == address {
			return i
		}
	}
	return -1
}
