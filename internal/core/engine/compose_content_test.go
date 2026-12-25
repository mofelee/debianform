package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mofelee/debianform/internal/core/graph"
	coreplan "github.com/mofelee/debianform/internal/core/plan"
	corestate "github.com/mofelee/debianform/internal/core/state"
)

const (
	composeProjectAddress = `host.server1.docker.compose["app"].project`
	composeFileAddress    = `host.server1.docker.compose["app"].file`
	composeEnvAddress     = `host.server1.docker.compose["app"].env_file["app"]`
	composeYAMLPath       = "/opt/app/compose.yaml"
	composeEnvPath        = "/opt/app/.env"
)

var (
	readPathPattern  = regexp.MustCompile(`^set -eu\nif \[ ! -e '([^']+)' \]; then`)
	writePathPattern = regexp.MustCompile(`(?s)^set -eu\ndest='([^']+)'\n.* -m '([0-7]+)' "\$tmp" "\$dest"\n$`)
)

// composeHost simulates remote files and one Compose project in memory. It never
// executes anything and refuses every command it does not know.
type composeHost struct {
	files map[string]string
	modes map[string]string
	// running holds the file content the containers were started with.
	running  map[string]string
	state    string
	failUp   bool
	commands []string
}

func newComposeHost() *composeHost {
	return &composeHost{files: map[string]string{}, modes: map[string]string{}, state: "absent"}
}

func (h *composeHost) Run(_ context.Context, _, script string) (Result, error) {
	if match := readPathPattern.FindStringSubmatch(script); match != nil {
		content, ok := h.files[match[1]]
		if !ok {
			return Result{Stdout: "missing\n"}, nil
		}
		return Result{Stdout: strings.Join([]string{"file", "root", "root", h.modes[match[1]], sha256Hex([]byte(content))}, "\n") + "\n"}, nil
	}
	const base = "'docker' 'compose' '-p' 'app' '-f' '/opt/app/compose.yaml' "
	command, ok := strings.CutPrefix(strings.TrimSuffix(script, "\n"), base)
	if !ok {
		return Result{}, fmt.Errorf("refusing unexpected command: %s", script)
	}
	switch command {
	case "'config' '--services' 2>/dev/null || true":
		return Result{Stdout: "web\n"}, nil
	case "'ps' '--all' '--format' 'json' 2>/dev/null || true":
		switch h.state {
		case "running":
			return Result{Stdout: `{"Service":"web","State":"running"}`}, nil
		case "stopped":
			return Result{Stdout: `{"Service":"web","State":"exited"}`}, nil
		default:
			return Result{}, nil
		}
	}
	command = strings.ReplaceAll(command, "'", "")
	h.commands = append(h.commands, command)
	switch strings.Fields(command)[0] {
	case "up":
		if h.failUp {
			return Result{}, fmt.Errorf("injected up failure")
		}
		h.state = "running"
		h.running = maps.Clone(h.files)
	case "stop":
		h.state = "stopped"
	case "down":
		h.state = "absent"
		h.running = nil
	default:
		return Result{}, fmt.Errorf("refusing unexpected command: %s", script)
	}
	return Result{}, nil
}

func (h *composeHost) RunInput(_ context.Context, _, script string, input io.Reader) (Result, error) {
	match := writePathPattern.FindStringSubmatch(script)
	if match == nil {
		return Result{}, fmt.Errorf("refusing unexpected command: %s", script)
	}
	data, err := io.ReadAll(input)
	h.files[match[1]] = string(data)
	h.modes[match[1]] = match[2]
	return Result{}, err
}

func (h *composeHost) RunCommand(_ context.Context, _, command string) (Result, error) {
	return Result{}, fmt.Errorf("refusing unexpected command: %s", command)
}

func (h *composeHost) takeCommands() []string {
	commands := h.commands
	h.commands = nil
	return commands
}

// composeProvider sends files and Compose projects through the native provider
// and keeps everything else, such as services and operations, in memory.
type composeProvider struct {
	*MemoryProvider
	native NativeProvider
}

func (p composeProvider) isNative(node graph.Node) bool {
	return node.Kind == "file" || node.Kind == "docker_compose_project"
}

func (p composeProvider) Plan(ctx context.Context, node graph.Node, prior *corestate.Resource) (ProviderPlan, error) {
	if p.isNative(node) {
		return p.native.Plan(ctx, node, prior)
	}
	return p.MemoryProvider.Plan(ctx, node, prior)
}

func (p composeProvider) Apply(ctx context.Context, step Step) (map[string]any, error) {
	if p.isNative(step.Node) {
		return p.native.Apply(ctx, step)
	}
	return p.MemoryProvider.Apply(ctx, step)
}

type composeFixture struct {
	t      *testing.T
	host   *composeHost
	engine Engine
}

func newComposeFixture(t *testing.T) *composeFixture {
	host := newComposeHost()
	return &composeFixture{t: t, host: host, engine: Engine{
		Backend:  NewMemoryBackend(),
		Provider: composeProvider{MemoryProvider: NewMemoryProvider(), native: NewNativeProvider(host)},
	}}
}

type composeConfig struct {
	state   string
	image   string
	token   string
	mode    string
	options string
	// fileBody and envBody replace the inline content.
	fileBody string
	envBody  string
}

func (c composeConfig) hcl() string {
	if c.state == "" {
		c.state = "running"
	}
	if c.mode == "" {
		c.mode = "0600"
	}
	if c.fileBody == "" {
		c.fileBody = fmt.Sprintf("content = %q", c.compose())
	}
	if c.envBody == "" {
		c.envBody = fmt.Sprintf("content = %q", c.env())
	}
	return fmt.Sprintf(`
host "server1" {
  docker {
    enable = true
    package { source = "none" }
    compose "app" {
      state     = %q
      directory = "/opt/app"
      %s
      service { enable = false }
      file {
        path = "/opt/app/compose.yaml"
        %s
      }
      env_file "app" {
        path = "/opt/app/.env"
        mode = %q
        %s
      }
    }
  }
}
`, c.state, c.options, c.fileBody, c.mode, c.envBody)
}

func (c composeConfig) compose() string { return "services: {web: {image: '" + c.image + "'}}\n" }
func (c composeConfig) env() string     { return "TOKEN=" + c.token + "\n" }

func (f *composeFixture) plan(config composeConfig) Plan {
	f.t.Helper()
	program, resources := fixtureProgramAndGraph(f.t, writeEngineConfig(f.t, config.hcl()))
	plan, err := f.engine.Plan(context.Background(), program, resources, Options{})
	if err != nil {
		f.t.Fatal(err)
	}
	return plan
}

func (f *composeFixture) tryApply(config composeConfig) error {
	f.t.Helper()
	program, resources := fixtureProgramAndGraph(f.t, writeEngineConfig(f.t, config.hcl()))
	_, err := f.engine.Apply(context.Background(), program, resources, Options{})
	return err
}

func (f *composeFixture) apply(config composeConfig) {
	f.t.Helper()
	if err := f.tryApply(config); err != nil {
		f.t.Fatal(err)
	}
}

func (f *composeFixture) assertClean(config composeConfig) {
	f.t.Helper()
	if plan := f.plan(config); len(plan.Steps) != 0 || len(plan.Operations) != 0 {
		f.t.Fatalf("plan is not clean: %#v", plan.Steps)
	}
}

func (f *composeFixture) assertRunning(config composeConfig) {
	f.t.Helper()
	if f.host.state != "running" || f.host.running[composeYAMLPath] != config.compose() || f.host.running[composeEnvPath] != config.env() {
		f.t.Fatalf("containers are %s with %q, want running with %q and %q", f.host.state, f.host.running, config.compose(), config.env())
	}
}

func (f *composeFixture) assertCommands(want ...string) {
	f.t.Helper()
	if got := f.host.takeCommands(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		f.t.Fatalf("docker compose commands = %q, want %q", got, want)
	}
}

func (f *composeFixture) editRecord(edit func(*corestate.Resource)) {
	f.t.Helper()
	program, _ := fixtureProgramAndGraph(f.t, writeEngineConfig(f.t, composeConfig{}.hcl()))
	st, err := f.engine.Backend.Read(context.Background(), program.Hosts[0])
	if err != nil {
		f.t.Fatal(err)
	}
	record, ok := st.Resources[composeProjectAddress]
	if !ok {
		f.t.Fatal("project record is missing")
	}
	edit(&record)
	st.Resources[composeProjectAddress] = record
	if _, err := f.engine.Backend.Write(context.Background(), program.Hosts[0], st); err != nil {
		f.t.Fatal(err)
	}
}

// makeLegacy rewrites the project record as releases without the digest did.
func (f *composeFixture) makeLegacy() {
	f.t.Helper()
	f.editRecord(func(record *corestate.Resource) {
		delete(record.Desired, composeContentDigestField)
		record.DesiredDigest = corestate.DesiredDigest(record.Desired)
	})
}

func TestComposeContentChangeConvergesProject(t *testing.T) {
	first := composeConfig{image: "nginx:1.27", token: "one"}
	for name, next := range map[string]composeConfig{
		"compose file": {image: "nginx:1.28", token: "one"},
		"env file":     {image: "nginx:1.27", token: "two"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newComposeFixture(t)
			f.apply(first)
			f.assertCommands("up -d --pull missing")
			f.assertClean(first)

			next.options = "pull = \"always\"\nrecreate = \"always\"\nremove_orphans = true"
			first := first
			first.options = next.options
			f.apply(first)
			f.host.takeCommands()

			if !hasStepAction(f.plan(next), composeProjectAddress, ActionUpdate) {
				t.Fatal("plan does not update the project")
			}
			f.assertCommands()
			f.apply(next)
			f.assertCommands("up -d --pull always --force-recreate --remove-orphans")
			f.assertRunning(next)
			f.assertClean(next)
		})
	}
}

func TestComposeSourceContentChangeConvergesProject(t *testing.T) {
	dir := t.TempDir()
	yaml, env := filepath.Join(dir, "compose.yaml"), filepath.Join(dir, "app.env")
	write := func(config composeConfig) {
		t.Helper()
		for path, content := range map[string]string{yaml: config.compose(), env: config.env()} {
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	f := newComposeFixture(t)
	for _, config := range []composeConfig{{image: "a", token: "one"}, {image: "b", token: "one"}, {image: "b", token: "two"}} {
		config.fileBody = fmt.Sprintf("source = %q", yaml)
		config.envBody = fmt.Sprintf("source = %q", env)
		write(config)
		f.apply(config)
		f.assertCommands("up -d --pull missing")
		f.assertRunning(config)
		f.assertClean(config)
	}
}

func TestComposeMetadataChangeDoesNotUpdateProject(t *testing.T) {
	f := newComposeFixture(t)
	config := composeConfig{image: "a", token: "one"}
	f.apply(config)
	f.host.takeCommands()

	config.mode = "0640"
	plan := f.plan(config)
	if !hasStepAction(plan, composeEnvAddress, ActionUpdate) || hasStepAction(plan, composeProjectAddress, ActionUpdate) {
		t.Fatalf("mode change plan = %#v, want only the env file", plan.Steps)
	}
	f.apply(config)
	f.assertCommands()
	f.assertClean(config)
}

func TestComposeFailedUpIsRetried(t *testing.T) {
	first := composeConfig{image: "a", token: "one"}
	second := composeConfig{image: "b", token: "one"}
	for name, tt := range map[string]struct {
		prepare func(*composeFixture)
		retry   composeConfig
	}{
		"same configuration":     {retry: second},
		"reverted configuration": {retry: first},
		"record without digest":  {prepare: (*composeFixture).makeLegacy, retry: second},
	} {
		t.Run(name, func(t *testing.T) {
			f := newComposeFixture(t)
			f.apply(first)
			if tt.prepare != nil {
				tt.prepare(f)
			}
			f.host.takeCommands()

			f.host.failUp = true
			for range 2 {
				if err := f.tryApply(second); err == nil || !strings.Contains(err.Error(), "injected up failure") {
					t.Fatalf("apply error = %v, want the injected failure", err)
				}
				f.assertCommands("up -d --pull missing")
			}
			if f.host.files[composeYAMLPath] != second.compose() {
				t.Fatal("the file should already be written when up fails")
			}

			f.host.failUp = false
			f.apply(tt.retry)
			f.assertCommands("up -d --pull missing")
			f.assertRunning(tt.retry)
			f.assertClean(tt.retry)
		})
	}
}

func TestComposeRepairedFileConvergesProject(t *testing.T) {
	f := newComposeFixture(t)
	config := composeConfig{image: "a", token: "one"}
	f.apply(config)
	f.host.takeCommands()

	// Someone edits the file and recreates the containers by hand.
	f.host.files[composeYAMLPath] = "manual"
	f.host.running = maps.Clone(f.host.files)
	f.host.failUp = true
	if err := f.tryApply(config); err == nil {
		t.Fatal("apply should fail")
	}
	f.host.failUp = false
	f.host.takeCommands()
	f.apply(config)
	f.assertCommands("up -d --pull missing")
	f.assertRunning(config)
	f.assertClean(config)
}

func TestComposeStoppedAndAbsentProjectsAreNotStarted(t *testing.T) {
	for _, tt := range []struct {
		state string
		stop  string
	}{{"stopped", "stop"}, {"absent", "down"}} {
		t.Run(tt.state, func(t *testing.T) {
			f := newComposeFixture(t)
			f.apply(composeConfig{image: "a", token: "one"})
			f.apply(composeConfig{image: "a", token: "one", state: tt.state})
			f.assertCommands("up -d --pull missing", tt.stop)

			next := composeConfig{image: "b", token: "two", state: tt.state}
			plan := f.plan(next)
			if !hasStepAction(plan, composeFileAddress, ActionUpdate) || hasStepAction(plan, composeProjectAddress, ActionUpdate) {
				t.Fatalf("plan = %#v, want only file updates", plan.Steps)
			}
			f.apply(next)
			f.assertCommands()
			f.assertClean(next)
			if f.host.state != tt.state {
				t.Fatalf("project is %s, want %s", f.host.state, tt.state)
			}

			next.state = "running"
			f.apply(next)
			f.assertCommands("up -d --pull missing")
			f.assertRunning(next)
		})
	}
}

func TestComposeRecordWithoutDigest(t *testing.T) {
	config := composeConfig{image: "a", token: "one"}

	t.Run("unchanged content is a no-op and gains the digest", func(t *testing.T) {
		f := newComposeFixture(t)
		f.apply(config)
		f.host.takeCommands()
		f.makeLegacy()
		f.assertClean(config)
		f.apply(config)
		f.assertCommands()
		f.editRecord(func(record *corestate.Resource) {
			if stringMapValue(record.Desired, composeContentDigestField) == "" {
				t.Fatalf("record has no digest: %#v", record.Desired)
			}
		})
		f.assertClean(config)
	})

	t.Run("changed content converges at once", func(t *testing.T) {
		f := newComposeFixture(t)
		f.apply(config)
		f.host.takeCommands()
		f.makeLegacy()
		next := composeConfig{image: "b", token: "one"}
		f.apply(next)
		f.assertCommands("up -d --pull missing")
		f.assertRunning(next)
		f.assertClean(next)
	})
}

func TestComposeProjectWithoutRecord(t *testing.T) {
	config := composeConfig{image: "a", token: "one"}
	existing := func(t *testing.T, yaml string) *composeFixture {
		f := newComposeFixture(t)
		f.host.files = map[string]string{composeYAMLPath: yaml, composeEnvPath: config.env()}
		f.host.modes = map[string]string{composeYAMLPath: "644", composeEnvPath: "600"}
		f.host.running = maps.Clone(f.host.files)
		f.host.state = "running"
		return f
	}

	t.Run("identical files are adopted", func(t *testing.T) {
		f := existing(t, config.compose())
		if !hasStepAction(f.plan(config), composeProjectAddress, ActionAdopt) {
			t.Fatal("project is not adopted")
		}
		f.apply(config)
		f.assertCommands()
		f.assertClean(config)
	})

	t.Run("different files converge and are retried", func(t *testing.T) {
		f := existing(t, "other")
		f.host.failUp = true
		if err := f.tryApply(config); err == nil {
			t.Fatal("apply should fail")
		}
		f.host.failUp = false
		f.host.takeCommands()
		f.apply(config)
		f.assertCommands("up -d --pull missing")
		f.assertRunning(config)
		f.assertClean(config)
		f.editRecord(func(record *corestate.Resource) {
			if record.Ownership != "adopted" {
				t.Fatalf("ownership = %q, want adopted for a project that already existed", record.Ownership)
			}
		})
	})
}

func TestComposeEnvContentDoesNotLeak(t *testing.T) {
	f := newComposeFixture(t)
	config := composeConfig{image: "a", token: "first-private-value"}
	f.apply(config)
	next := composeConfig{image: "a", token: "second-private-value"}
	plan := f.plan(next)
	doc := plan.Document(coreplan.Options{Debug: true})
	document := mustJSON(t, doc)
	f.apply(next)

	program, _ := fixtureProgramAndGraph(t, writeEngineConfig(t, next.hcl()))
	st, err := f.engine.Backend.Read(context.Background(), program.Hosts[0])
	if err != nil {
		t.Fatal(err)
	}
	state := mustJSON(t, st)
	for name, text := range map[string]string{"plan": document, "state": state, "project record": mustJSON(t, st.Resources[composeProjectAddress])} {
		if strings.Contains(text, "private-value") {
			t.Fatalf("%s leaks env content:\n%s", name, text)
		}
	}
	project := mustJSON(t, st.Resources[composeProjectAddress])
	for _, change := range doc.Changes {
		if change.Address == composeProjectAddress {
			project += mustJSON(t, change)
		}
	}
	for _, secret := range []composeConfig{config, next} {
		if strings.Contains(project, sha256Hex([]byte(secret.env()))) {
			t.Fatalf("project exposes the plain hash of the env file:\n%s", project)
		}
	}
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
