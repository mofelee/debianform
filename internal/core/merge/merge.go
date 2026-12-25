package merge

import (
	"fmt"
	"sort"

	"github.com/mofelee/debianform/internal/core/ir"
	"github.com/mofelee/debianform/internal/core/parser"
)

type CompileOptions struct {
	HostFilter                           string
	HostFacts                            map[string]ir.HostFacts
	SkipComponents                       bool
	ValidateRuntimeTemplates             bool
	SuppressSecretFileDeprecationWarning bool
	Warnings                             *[]ir.Warning
}

func Compile(cfg *parser.Config) (*ir.Program, error) {
	return CompileWithOptions(cfg, CompileOptions{})
}

func CompileWithOptions(cfg *parser.Config, opts CompileOptions) (*ir.Program, error) {
	compiler := &compiler{
		cfg:                               cfg,
		profileCache:                      map[string]resolvedProfile{},
		visiting:                          map[string]bool{},
		suppressSecretFileDeprecationWarn: opts.SuppressSecretFileDeprecationWarning,
		warnings:                          opts.Warnings,
	}

	names := make([]string, 0, len(cfg.Hosts))
	for name := range cfg.Hosts {
		names = append(names, name)
	}
	sort.Strings(names)

	components, err := componentTemplateSpecs(cfg.Components)
	if err != nil {
		return nil, err
	}
	if err := compiler.validateVariableValues(); err != nil {
		return nil, err
	}
	variables, err := variableSpecs(cfg)
	if err != nil {
		return nil, err
	}
	scripts, err := rootScriptDefinitionSpecs(cfg.Scripts)
	if err != nil {
		return nil, err
	}
	program := &ir.Program{
		Hosts:      make([]ir.HostSpec, 0, len(names)),
		Variables:  variables,
		Components: components,
		Scripts:    scripts,
	}
	mounted := map[string]struct{}{}
	for _, name := range names {
		if opts.HostFilter != "" && name != opts.HostFilter {
			continue
		}
		host := cfg.Hosts[name]
		raw := parser.MapValue(nil, host.Source)
		asserts := []parser.Assert{}
		declarations := [][]parser.ComponentInstance{}
		for _, importName := range host.Imports {
			profile, err := compiler.resolveProfile(importName, nil)
			if err != nil {
				return nil, err
			}
			merged, err := Merge(raw, profile.Body)
			if err != nil {
				return nil, fmt.Errorf("%s:%d: host %q import profile.%s: %w", host.Source.File, host.Source.Line, host.Name, importName, err)
			}
			raw = merged
			asserts = append(asserts, profile.Asserts...)
			declarations = append(declarations, profile.Mounts...)
		}
		merged, err := Merge(raw, host.Body)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: host %q: %w", host.Source.File, host.Source.Line, host.Name, err)
		}
		asserts = append(asserts, host.Asserts...)
		mounts, err := mergeComponentMounts(host, append(declarations, host.Components), cfg.Components)
		if err != nil {
			return nil, err
		}
		for _, mount := range mounts {
			mounted[mount.Template] = struct{}{}
		}
		spec, err := compiler.buildHostSpec(host, merged)
		if err != nil {
			return nil, err
		}
		if facts, ok := opts.HostFacts[host.Name]; ok {
			if err := applyHostFacts(&spec, facts); err != nil {
				return nil, err
			}
		}
		spec.Moves = movedSpecs(cfg.Moves, host.Name)
		hostScripts, err := compiler.hostScriptSpecs(spec)
		if err != nil {
			return nil, err
		}
		spec.Scripts = hostScripts
		if err := validateNetworkdActivationRefs(spec.Systemd.Networkd, nil, hostScripts); err != nil {
			return nil, err
		}
		if opts.ValidateRuntimeTemplates {
			if err := compiler.validateRuntimeComponentTemplates(mounts, spec); err != nil {
				return nil, err
			}
		} else if !opts.SkipComponents {
			components, err := compiler.instantiateComponents(mounts, spec)
			if err != nil {
				return nil, err
			}
			spec.Components = components
			artifactIndex := artifactInstallAddresses(spec.Name, components)
			if err := resolveArtifactDependencies(spec.ExplicitDependencies, artifactIndex); err != nil {
				return nil, err
			}
			for i := range spec.Components {
				if err := resolveArtifactDependencies(spec.Components[i].ExplicitDependencies, artifactIndex); err != nil {
					return nil, err
				}
			}
		}
		if err := validateHostSpec(spec); err != nil {
			return nil, err
		}
		if err := evaluateAssertions(asserts, spec); err != nil {
			return nil, err
		}
		program.Hosts = append(program.Hosts, spec)
	}
	if !opts.SkipComponents {
		compiler.warnUntriggeredScripts(mounted)
	}
	return program, nil
}

func movedSpecs(moves []parser.Moved, host string) []ir.MovedSpec {
	if len(moves) == 0 {
		return nil
	}
	out := make([]ir.MovedSpec, 0, len(moves))
	for _, move := range moves {
		out = append(out, ir.MovedSpec{
			From:       fmt.Sprintf("host.%s.components.%s", host, move.From),
			To:         fmt.Sprintf("host.%s.components.%s", host, move.To),
			Source:     move.Source,
			FromSource: move.FromSource,
			ToSource:   move.ToSource,
		})
	}
	return out
}

func variableSpecs(cfg *parser.Config) (map[string]ir.VariableSpec, error) {
	if len(cfg.Variables) == 0 {
		return nil, nil
	}
	out := make(map[string]ir.VariableSpec, len(cfg.Variables))
	for _, name := range sortedKeys(cfg.Variables) {
		variable := cfg.Variables[name]
		if err := validateVariableDefinition(variable); err != nil {
			return nil, err
		}
		var defaultValue any
		if normalized, ok := cfg.VariableValues[name]; ok {
			defaultValue = parserValueToAny(normalized)
		} else if variable.Default != nil {
			normalized, err := normalizeVariable(variable, *variable.Default)
			if err != nil {
				return nil, err
			}
			defaultValue = parserValueToAny(normalized)
		}
		out[name] = ir.VariableSpec{
			Name:        variable.Name,
			Type:        variable.Type,
			TypeExpr:    variable.TypeExpr,
			TypeSpec:    componentInputTypeSpecToIR(variable.TypeSpec),
			Description: variable.Description,
			Default:     defaultValue,
			Sensitive:   variable.Sensitive,
			Nullable:    variable.Nullable,
			Ephemeral:   variable.Ephemeral,
			Const:       variable.Const,
			Deprecated:  variable.Deprecated,
			Validations: variableValidationSpecs(variable.Validations),
			Source:      variable.Source,
		}
	}
	return out, nil
}

type compiler struct {
	cfg                               *parser.Config
	profileCache                      map[string]resolvedProfile
	visiting                          map[string]bool
	suppressSecretFileDeprecationWarn bool
	warnings                          *[]ir.Warning
}

type resolvedProfile struct {
	Body    parser.Value
	Asserts []parser.Assert
	// Mounts holds the component mounts of the imported profiles and then of the
	// profile itself, one entry per block, in the order they are applied.
	Mounts [][]parser.ComponentInstance
}
