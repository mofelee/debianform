package merge

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/mofelee/debianform/internal/core/ir"
	"github.com/mofelee/debianform/internal/core/parser"
)

// componentMount is a component instance after the declarations of all imported
// profiles and the host have been combined. The embedded Source is the location
// of the last declaration.
type componentMount struct {
	parser.ComponentInstance
	// templateSource is the declaration that selected the template.
	templateSource ir.SourceRef
	// origins lists every contributing declaration in application order.
	origins []ir.SourceRef
	// onHost reports whether the last declaration is in the host block.
	onHost bool
	// instances holds the expanded instances of a for_each mount. The mount
	// itself is then not instantiated.
	instances []componentMount
	// conflict is a source mismatch that no later declaration has replaced or
	// removed yet.
	conflict error
}

// mergeComponentMounts applies component declarations block by block: imported
// profiles in import order, depth first, and the host block last. An instance
// keeps the position of its first declaration. A for_each mount is replaced by
// its instances in key order.
func mergeComponentMounts(host parser.Host, blocks [][]parser.ComponentInstance, templates map[string]parser.Component) ([]componentMount, error) {
	mounts := []componentMount{}
	for i, block := range blocks {
		onHost := i == len(blocks)-1
		seen := map[string]ir.SourceRef{}
		for _, instance := range block {
			if instance.Name == "" {
				return nil, mountErrorf(instance.Source, "component instance name must be non-empty")
			}
			if previous, exists := seen[instance.Name]; exists {
				return nil, mountErrorf(instance.Source, "duplicate component instance %q; first declared at %s", instance.Name, sourceLocation(previous))
			}
			seen[instance.Name] = instance.Source

			index := slices.IndexFunc(mounts, func(mount componentMount) bool { return mount.Name == instance.Name })
			if index < 0 && instance.Remove {
				return nil, mountErrorf(instance.Source, "cannot remove component instance %q: no imported profile mounts it (host.%s at %s)", instance.Name, host.Name, sourceLocation(host.Source))
			}
			if index < 0 && instance.Template == "" {
				return nil, mountErrorf(instance.Source, "source is required because no imported profile mounts component instance %q (host.%s at %s)", instance.Name, host.Name, sourceLocation(host.Source))
			}
			if instance.Remove {
				mounts = slices.Delete(mounts, index, index+1)
				continue
			}
			var inherited componentMount
			if index >= 0 && !instance.Replace {
				inherited = mounts[index]
			}
			merged, err := inherited.apply(instance, onHost)
			if err != nil {
				return nil, err
			}
			if index < 0 {
				mounts = append(mounts, merged)
			} else {
				mounts[index] = merged
			}
		}
	}
	expanded := make([]componentMount, 0, len(mounts))
	for _, mount := range mounts {
		if mount.conflict != nil {
			return nil, mount.withOrigins(ir.HostSpec{Name: host.Name, Source: host.Source}, mount.conflict)
		}
		if mount.ForEach == nil {
			expanded = append(expanded, mount)
			continue
		}
		// Without instances, nothing else would report a wrong reference.
		if _, ok := templates[mount.Template]; !ok {
			return nil, mount.withOrigins(ir.HostSpec{Name: host.Name, Source: host.Source}, mountErrorf(mount.Source, "unknown component.%s", mount.Template))
		}
		expanded = append(expanded, mount.instances...)
	}
	return expanded, nil
}

// apply applies a later declaration to the mount and to its for_each instances.
// A declaration without for_each applies to every inherited instance.
func (m componentMount) apply(instance parser.ComponentInstance, onHost bool) (componentMount, error) {
	merged, err := m.overlay(instance)
	if err != nil {
		return componentMount{}, err
	}
	merged.onHost = onHost

	var declarations []parser.ComponentInstance
	switch {
	case instance.ForEach != nil:
		// Profiles can import the same profile more than once, so the same
		// declaration can be applied again.
		if len(m.origins) > 0 && (m.ForEach == nil || m.ForEach.Source != instance.ForEach.Source) {
			return componentMount{}, mountErrorf(instance.ForEach.Source, "for_each cannot be added to or changed on component instance %q, which is already mounted at %s; use source = force(component.%s) to replace the inherited mount", instance.Name, sourceLocation(m.templateSource), cmp.Or(instance.Template, merged.Template))
		}
		declarations = instance.ForEach.Instances
	case m.ForEach != nil:
		merged.ForEach = m.ForEach
		for _, inherited := range m.instances {
			declaration := instance
			declaration.Name = inherited.Name
			declaration.Mount = inherited.Mount
			declaration.Key = inherited.Key
			declarations = append(declarations, declaration)
		}
	}

	merged.instances = make([]componentMount, 0, len(declarations))
	for i, declaration := range declarations {
		var inherited componentMount
		if m.ForEach != nil {
			inherited = m.instances[i]
		}
		expanded, err := inherited.overlay(declaration)
		if err != nil {
			return componentMount{}, err
		}
		expanded.onHost = onHost
		merged.instances = append(merged.instances, expanded)
	}
	return merged, nil
}

// overlay applies a later declaration of the same instance. The zero mount
// stands for "nothing inherited".
func (m componentMount) overlay(instance parser.ComponentInstance) (componentMount, error) {
	merged := m
	merged.ComponentInstance = instance
	merged.origins = append(slices.Clone(m.origins), instance.Source)

	switch {
	case m.Template == "":
		merged.templateSource = instance.Source
	case instance.Template != "" && instance.Template != m.Template && m.conflict == nil:
		merged.Template = m.Template
		merged.conflict = mountErrorf(instance.Source, "component instance %q uses component.%s, but it is already mounted from component.%s at %s; use source = force(component.%s) to replace the inherited mount", instance.Name, instance.Template, m.Template, sourceLocation(m.templateSource), instance.Template)
	default:
		merged.Template = m.Template
	}

	inputs := map[string]parser.Value{}
	if !instance.ReplaceInputs {
		inputs = copyMap(m.Inputs)
	}
	for _, name := range sortedKeys(instance.Inputs) {
		value := instance.Inputs[name]
		previous, inherited := inputs[name]
		switch value.Modifier {
		case parser.ModifierUnset:
			delete(inputs, name)
			continue
		case parser.ModifierBefore, parser.ModifierAfter:
			if inherited {
				return componentMount{}, mountErrorf(value.Source, "%s() cannot be used to override a component input; the new value replaces the one at %s", value.Modifier, sourceLocation(previous.Source))
			}
		}
		inputs[name] = value.WithoutModifier()
	}
	merged.Inputs = inputs

	if !instance.StagingRootSet && !instance.StagingRootUnset {
		merged.StagingRoot = m.StagingRoot
		merged.StagingRootSet = m.StagingRootSet
		merged.StagingRootSource = m.StagingRootSource
	}
	return merged, nil
}

// withOrigins adds the profile and host locations to an error about a mount
// that involves a profile.
func (m componentMount) withOrigins(host ir.HostSpec, err error) error {
	if m.onHost && len(m.origins) == 1 {
		return err
	}
	locations := []string{}
	for _, origin := range m.origins {
		if location := sourceLocation(origin); !slices.Contains(locations, location) {
			locations = append(locations, location)
		}
	}
	if !m.onHost {
		locations = append(locations, sourceLocation(host.Source))
	}
	return fmt.Errorf("%w (component instance %q on host.%s is declared through %s)", err, m.Name, host.Name, strings.Join(locations, " -> "))
}

func sourceLocation(source ir.SourceRef) string {
	return fmt.Sprintf("%s:%d:%s", source.File, source.Line, source.Path)
}

func mountErrorf(source ir.SourceRef, format string, args ...any) error {
	return fmt.Errorf("%s: %s", sourceLocation(source), fmt.Sprintf(format, args...))
}
