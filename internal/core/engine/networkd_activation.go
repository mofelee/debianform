package engine

import (
	"slices"

	"github.com/mofelee/debianform/internal/core/graph"
	corestate "github.com/mofelee/debianform/internal/core/state"
)

// networkdPendingField lists the activation operations that have not succeeded
// since a networkd resource last changed. It is stored before anything changes,
// so an interrupted or failed activation resumes although the file matches.
const networkdPendingField = "activation_pending"

// networkdActivation plans which links an apply recreates.
type networkdActivation struct {
	// triggers maps a resource to the activation operations it can trigger.
	triggers map[string][]graph.Operation
	// recreating holds the netdevs whose links do not use the desired content.
	recreating map[string]bool
}

func newNetworkdActivation(operations []graph.Operation) networkdActivation {
	triggers := map[string][]graph.Operation{}
	for _, operation := range operations {
		if operation.Networkd != nil && operation.Networkd.Reload {
			continue
		}
		for _, address := range operation.TriggeredBy {
			triggers[address] = append(triggers[address], operation)
		}
	}
	return networkdActivation{triggers: triggers, recreating: map[string]bool{}}
}

func isNetworkdKind(kind string) bool {
	return kind == "networkd_netdev" || kind == "networkd_network"
}

func recreatesLink(operation graph.Operation) bool {
	return operation.Networkd != nil && operation.Networkd.Recreate != ""
}

// plan finds the netdevs to recreate and turns a converged resource with a
// pending activation into an update. Adopting a netdev, changing only its
// ownership or mode, or adding recreate to it does not touch the link.
func (a networkdActivation) plan(nodes []graph.Node, plans map[string]ProviderPlan, priors map[string]*corestate.Resource) error {
	for _, node := range nodes {
		triggers := a.triggers[node.Address]
		if !isNetworkdKind(node.Kind) || ensureAbsent(node) || len(triggers) == 0 {
			continue
		}
		plan := plans[node.Address]
		pending := pendingNetworkdActivation(priors[node.Address])
		if slices.ContainsFunc(triggers, recreatesLink) {
			changes, err := fileContentChanges(node, plan)
			if err != nil {
				return err
			}
			unfinished := slices.ContainsFunc(pending, graph.IsNetworkdRecreateAddress)
			if changes || unfinished {
				a.recreating[node.Address] = true
			}
		}
		if len(pending) > 0 && (plan.Action == "" || plan.Action == ActionNoOp || plan.Action == ActionAdopt) {
			plan.Action = ActionUpdate
			plan.Summary = "resume networkd activation of " + identity(node)
			plans[node.Address] = plan
		}
	}
	return nil
}

// operations limits link recreation to the netdevs that need it.
func (a networkdActivation) operations(operations []graph.Operation) []graph.Operation {
	out := make([]graph.Operation, 0, len(operations))
	for _, operation := range operations {
		if recreatesLink(operation) {
			operation.TriggeredBy = slices.DeleteFunc(slices.Clone(operation.TriggeredBy), func(address string) bool {
				return !a.recreating[address]
			})
		}
		out = append(out, operation)
	}
	return out
}

// adapt adds the recreated links to the shared reload and drops the
// reconfigure operations that recreation replaces.
func (a networkdActivation) adapt(steps []OperationStep, operations []graph.Operation) []OperationStep {
	active := make([]graph.Operation, 0, len(steps))
	for _, step := range steps {
		active = append(active, step.Operation)
	}
	recreated := graph.NetworkdRecreatedLinks(active)
	if len(recreated) == 0 {
		return steps
	}
	out := make([]OperationStep, 0, len(steps))
	for _, step := range steps {
		operation, ok := step.Operation.WithRecreatedNetworkdLinks(recreated[step.Operation.Host])
		if ok {
			step.Operation = operation
			out = append(out, step)
		}
	}
	return filterInactiveOperationDependencies(out, operations)
}

// track selects the resources whose activation must complete. These are the
// netdevs that declare recreate, everything activated together with a
// recreated link on the same host, and resources resuming such an activation.
func (a networkdActivation) track(steps []Step, operations []OperationStep) {
	recreatingHosts := map[string]bool{}
	for _, operation := range operations {
		if recreatesLink(operation.Operation) {
			recreatingHosts[operation.Operation.Host] = true
		}
	}
	for i := range steps {
		step := &steps[i]
		if !isNetworkdKind(step.Node.Kind) || !triggersOperation(step.Action) || step.Action == ActionDelete {
			continue
		}
		if !recreatingHosts[step.Host] &&
			!slices.ContainsFunc(a.triggers[step.Address], recreatesLink) &&
			len(pendingNetworkdActivation(step.Prior)) == 0 {
			continue
		}
		for j := range operations {
			operation := &operations[j]
			if operation.Operation.Networkd != nil && operation.Operation.Networkd.Reload ||
				!slices.Contains(operation.TriggerAddresses, step.Address) {
				continue
			}
			operation.networkdActivation = true
			step.activation = append(step.activation, operation.Address)
		}
	}
}

func pendingNetworkdActivation(prior *corestate.Resource) []string {
	if prior == nil {
		return nil
	}
	return stringListMapValue(prior.Observed, networkdPendingField)
}

// trackNetworkdActivation records the planned activation of resources that are
// already in state before their files change.
func trackNetworkdActivation(st corestate.State, host string, plan Plan) bool {
	changed := false
	for _, step := range plan.Steps {
		if step.Host != host || len(step.activation) == 0 {
			continue
		}
		resource, exists := st.Resources[step.Address]
		if !exists || slices.Equal(pendingNetworkdActivation(&resource), step.activation) {
			continue
		}
		resource.Observed = withNetworkdActivation(resource.Observed, step.activation)
		st.Resources[step.Address] = resource
		changed = true
	}
	return changed
}

func withNetworkdActivation(observed map[string]any, activation []string) map[string]any {
	if len(activation) == 0 {
		return observed
	}
	out := cloneMap(observed)
	out[networkdPendingField] = slices.Clone(activation)
	return out
}

func completeNetworkdActivation(st corestate.State, step OperationStep, now string) {
	for _, address := range step.TriggerAddresses {
		resource, exists := st.Resources[address]
		if !exists {
			continue
		}
		pending := pendingNetworkdActivation(&resource)
		remaining := slices.DeleteFunc(slices.Clone(pending), func(operation string) bool {
			return operation == step.Address
		})
		if len(remaining) == len(pending) {
			continue
		}
		resource.Observed = cloneMap(resource.Observed)
		if len(remaining) == 0 {
			delete(resource.Observed, networkdPendingField)
		} else {
			resource.Observed[networkdPendingField] = remaining
		}
		resource.UpdatedAt = now
		st.Resources[address] = resource
	}
}

// blockingDependencies keeps the waits for recreated links in a stable order
// without letting one missing link block, and later recreate, the others.
func blockingDependencies(step OperationStep, dependencies []string, active map[string]OperationStep) []string {
	if !recreatesLink(step.Operation) {
		return dependencies
	}
	return slices.DeleteFunc(slices.Clone(dependencies), func(address string) bool {
		return recreatesLink(active[address].Operation)
	})
}
