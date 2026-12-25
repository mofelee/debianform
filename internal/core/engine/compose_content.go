package engine

import (
	"github.com/mofelee/debianform/internal/core/graph"
	corestate "github.com/mofelee/debianform/internal/core/state"
)

const composeContentDigestField = "content_digest"

// trackComposeContent maintains the content digest that a running Compose
// project was last converged with. Two records need care:
//
//   - A record written before the digest existed takes the desired digest, so an
//     upgrade alone does not update every project. Files that differ on the host
//     still trigger an update through planComposeContent.
//   - A project in converging is about to change. Its digest is cleared first, so
//     a failed or interrupted run is retried even if the files are already
//     written or the configuration is reverted meanwhile.
func trackComposeContent(st corestate.State, host string, nodes []graph.Node, converging map[string]bool) (corestate.State, bool) {
	changed := false
	for _, node := range nodes {
		if node.Host != host || node.Kind != "docker_compose_project" {
			continue
		}
		digest := stringDesired(node, composeContentDigestField)
		record, exists := st.Resources[node.Address]
		if digest == "" || !exists || stringMapValue(record.Desired, "state") != "running" {
			continue
		}
		recorded, known := record.Desired[composeContentDigestField].(string)
		next := recorded
		if !known {
			next = digest
		}
		if converging[node.Address] {
			next = ""
		}
		if known && next == recorded {
			continue
		}
		record.Desired = cloneMap(record.Desired)
		record.Desired[composeContentDigestField] = next
		record.DesiredDigest = corestate.DesiredDigest(record.Desired)
		st.Resources[node.Address] = record
		changed = true
	}
	return st, changed
}

func convergingComposeProjects(plan Plan) map[string]bool {
	out := map[string]bool{}
	for _, step := range plan.Steps {
		if step.Node.Kind == "docker_compose_project" && step.Action == ActionUpdate {
			out[step.Address] = true
		}
	}
	return out
}

// planComposeContent turns a project that looks converged into an update when
// its containers cannot be known to use the desired files: a file is about to
// change on the host, or DebianForm wrote the files but has no record that the
// project was converged afterwards.
func planComposeContent(nodes []graph.Node, plans map[string]ProviderPlan, priors map[string]*corestate.Resource) error {
	files := map[string][]graph.Node{}
	for _, node := range nodes {
		if name := stringDesired(node, "compose"); name != "" && node.Kind == "file" {
			files[name] = append(files[name], node)
		}
	}
	for _, node := range nodes {
		if node.Kind != "docker_compose_project" || stringDesired(node, "state") != "running" {
			continue
		}
		plan := plans[node.Address]
		if plan.Action != ActionNoOp && plan.Action != ActionAdopt {
			continue
		}
		for _, file := range files[stringDesired(node, "name")] {
			filePlan := plans[file.Address]
			stale := priors[node.Address] == nil && filePlan.Action != ActionAdopt
			if !stale {
				var err error
				if stale, err = fileContentChanges(file, filePlan); err != nil {
					return err
				}
			}
			if stale {
				plan.Action = ActionUpdate
				plan.Summary = "update docker compose project " + stringDesired(node, "project")
				plans[node.Address] = plan
				break
			}
		}
	}
	return nil
}

// fileContentChanges ignores updates that touch only ownership or mode.
func fileContentChanges(node graph.Node, plan ProviderPlan) (bool, error) {
	switch plan.Action {
	case ActionCreate:
		return true, nil
	case ActionUpdate:
		current := stringMapValue(plan.Observed, "sha256")
		if current == "" {
			return true, nil
		}
		want, err := desiredContentSHA(node)
		return want != current, err
	default:
		return false, nil
	}
}
