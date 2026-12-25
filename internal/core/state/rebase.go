package state

import "encoding/json"

// ChangeActionDigestField is the observed field that records the desired digest
// for which a change action, such as a service restart, has completed.
const ChangeActionDigestField = "change_action_digest"

// RebaseDesired re-keys the desired values and digests of a record whose address
// changed. It reports false, and changes only copies, if the desired values
// differ from the record by more than the owning component.
func RebaseDesired(resource Resource, desired map[string]any) (Resource, bool) {
	oldDigest := resource.DesiredDigest
	resource.Desired = cloneMap(resource.Desired)
	resource.Observed = cloneMap(resource.Observed)
	resource.Lifecycle = cloneLifecycle(resource.Lifecycle)
	resource.DependsOn = append([]string(nil), resource.DependsOn...)
	if !sameDesiredExceptComponent(resource.Desired, desired) {
		return resource, false
	}
	resource.Desired = SanitizeDesired(desired)
	resource.DesiredDigest = DesiredDigest(desired)
	rebaseObservedDigests(resource.Observed, oldDigest, resource.DesiredDigest)
	return resource, true
}

func rebaseObservedDigests(observed map[string]any, from, to string) {
	for _, key := range []string{"desired_digest", ChangeActionDigestField} {
		if digest, ok := observed[key].(string); ok && digest == from {
			observed[key] = to
		}
	}
}

func sameDesiredExceptComponent(prior, desired map[string]any) bool {
	left, leftOK := comparableDesired(prior)
	right, rightOK := comparableDesired(desired)
	return leftOK && rightOK && left == right
}

// comparableDesired normalizes through JSON because values read back from state
// no longer have the Go types, and therefore the digest, of the graph values.
func comparableDesired(desired map[string]any) (string, bool) {
	sanitized := SanitizeDesired(desired)
	delete(sanitized, "component")
	data, err := json.Marshal(sanitized)
	if err != nil {
		return "", false
	}
	var normalized any
	if err := json.Unmarshal(data, &normalized); err != nil {
		return "", false
	}
	return Digest(normalized), true
}
