package engine

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mofelee/debianform/internal/core/graph"
	corestate "github.com/mofelee/debianform/internal/core/state"
)

const (
	recreateReload = "host.server1.systemd.networkd.restart"
	recreateWG0    = `host.server1.systemd.networkd.recreate["wg0"]`
	recreateWG1    = `host.server1.systemd.networkd.recreate["wg1"]`
	reconfigureWG0 = `host.server1.systemd.networkd.reconfigure["wg0"]`
	reconfigureLAN = `host.server1.systemd.networkd.reconfigure["lan0"]`
	refreshRoutes  = `host.server1.script["refresh_routes"]`
	netdevWG0      = `host.server1.systemd.networkd.netdev["10-wg0"]`
	netdevWG1      = `host.server1.systemd.networkd.netdev["10-wg1"]`
	networkWG0     = `host.server1.systemd.networkd.network["20-wg0"]`
)

// recreateProvider injects failures into operations and resource writes.
type recreateProvider struct {
	*MemoryProvider
	failOperation string
	// failAfterWrite simulates losing the connection after a file was written.
	failAfterWrite string
}

func (p *recreateProvider) RunOperation(ctx context.Context, operation graph.Operation) (OperationResult, error) {
	result, err := p.MemoryProvider.RunOperation(ctx, operation)
	if operation.Address == p.failOperation {
		return result, errors.New("injected operation failure")
	}
	return result, err
}

func (p *recreateProvider) Apply(ctx context.Context, step Step) (map[string]any, error) {
	observed, err := p.MemoryProvider.Apply(ctx, step)
	if step.Address == p.failAfterWrite {
		return nil, errors.New("injected connection loss")
	}
	return observed, err
}

type recreateHost struct {
	t        *testing.T
	engine   Engine
	backend  *MemoryBackend
	provider *recreateProvider
}

func newRecreateHost(t *testing.T) *recreateHost {
	t.Helper()
	backend := NewMemoryBackend()
	provider := &recreateProvider{MemoryProvider: NewMemoryProvider()}
	return &recreateHost{t: t, engine: Engine{Backend: backend, Provider: provider}, backend: backend, provider: provider}
}

func (h *recreateHost) apply(config string) (Plan, []string, error) {
	h.t.Helper()
	program, resourceGraph := fixtureProgramAndGraph(h.t, writeEngineConfig(h.t, config))
	h.provider.Operations = nil
	plan, err := h.engine.Apply(context.Background(), program, resourceGraph, Options{Parallel: 4, PerHostParallel: 4})
	return plan, h.provider.Operations, err
}

func (h *recreateHost) mustApply(config string, want ...string) Plan {
	h.t.Helper()
	plan, operations, err := h.apply(config)
	if err != nil {
		h.t.Fatal(err)
	}
	if !slices.Equal(operations, want) {
		h.t.Fatalf("operations = %q, want %q", operations, want)
	}
	return plan
}

func (h *recreateHost) pending(address string) []string {
	h.t.Helper()
	resource, ok := hostState(h.t, h.backend).Resources[address]
	if !ok {
		h.t.Fatalf("%s is missing from state", address)
	}
	return pendingNetworkdActivation(&resource)
}

func (h *recreateHost) assertConverged(config string) {
	h.t.Helper()
	plan := h.mustApply(config)
	if len(plan.Steps) != 0 || len(plan.Operations) != 0 {
		h.t.Fatalf("converged plan = %#v / %#v", plan.Steps, plan.Operations)
	}
	for address, resource := range hostState(h.t, h.backend).Resources {
		if _, exists := resource.Observed[networkdPendingField]; exists {
			h.t.Fatalf("%s still has a pending activation: %#v", address, resource.Observed)
		}
	}
}

type recreateConfig struct {
	mtu0, mtu1, metric int
	mode               string
	withoutRecreate    bool
}

func (c recreateConfig) String() string {
	mode := c.mode
	if mode == "" {
		mode = "0644"
	}
	activation := func(name, extra string) string {
		if c.withoutRecreate {
			return ""
		}
		return fmt.Sprintf("activation {\nrecreate = [%q]\n%s\n}", name, extra)
	}
	return fmt.Sprintf(`
script "refresh_routes" {
  mode = "once"
  run  = "birdc reload out kernel4"
}

host "server1" {
  systemd {
    networkd {
      netdev "10-wg0" {
        mode   = %q
        netdev = {
          Name     = "wg0"
          Kind     = "wireguard"
          MTUBytes = %d
        }
        %s
      }
      netdev "10-wg1" {
        netdev = {
          Name     = "wg1"
          Kind     = "wireguard"
          MTUBytes = %d
        }
        %s
      }
      network "20-wg0" {
        content = "[Match]\nName=wg0\n\n[Route]\nMetric=%d\n"
        activation {
          reconfigure = ["wg0"]
          post_reload = script.refresh_routes
        }
      }
    }
  }
}
`, mode, c.mtu0, activation("wg0", `reconfigure = ["wg0", "lan0"]`), c.mtu1, activation("wg1", ""), c.metric)
}

func TestNetworkdRecreateSharesReloadAndRunsInOrder(t *testing.T) {
	host := newRecreateHost(t)
	config := recreateConfig{mtu0: 1420, mtu1: 1420, metric: 1}
	host.mustApply(config.String(), recreateReload, recreateWG0, recreateWG1, reconfigureLAN, refreshRoutes)
	host.assertConverged(config.String())

	config.mtu0, config.mtu1 = 1380, 1380
	plan := host.mustApply(config.String(), recreateReload, recreateWG0, recreateWG1, reconfigureLAN)
	reload := operationStepFor(plan, recreateReload).Operation
	for _, want := range []string{"wg0, wg1", "interrupting their traffic"} {
		if !strings.Contains(reload.Summary, want) {
			t.Fatalf("reload summary %q does not contain %q", reload.Summary, want)
		}
	}
	if strings.Count(reload.CommandPreview, "networkctl reload") != 1 || !strings.Contains(reload.CommandPreview, "for link in 'wg0' 'wg1'; do") {
		t.Fatalf("reload command = %s", reload.CommandPreview)
	}
	assertScriptOrder(t, reload.CommandPreview, "ip link delete dev", "networkctl reload")
	if lan := operationStepFor(plan, reconfigureLAN).Operation; !slices.Contains(lan.DependsOn, recreateWG1) || slices.Contains(lan.DependsOn, reconfigureWG0) {
		t.Fatalf("reconfigure dependencies = %q", lan.DependsOn)
	}
	host.assertConverged(config.String())

	config.mtu1 = 1300
	plan = host.mustApply(config.String(), recreateReload, recreateWG1)
	if command := operationStepFor(plan, recreateReload).Operation.CommandPreview; strings.Contains(command, "wg0") {
		t.Fatalf("an unchanged link is deleted: %s", command)
	}
	host.assertConverged(config.String())
}

func TestNetworkdRecreateRunsOnlyForContentChanges(t *testing.T) {
	host := newRecreateHost(t)
	config := recreateConfig{mtu0: 1420, mtu1: 1420, metric: 1, withoutRecreate: true}
	host.mustApply(config.String(), recreateReload, reconfigureWG0, refreshRoutes)

	// Declaring recreate is not a change of the link.
	config.withoutRecreate = false
	host.assertConverged(config.String())

	// A network change reconfigures the link and leaves it in place.
	config.metric = 2
	plan := host.mustApply(config.String(), recreateReload, reconfigureWG0, refreshRoutes)
	if command := operationStepFor(plan, recreateReload).Operation.CommandPreview; strings.Contains(command, "ip link") {
		t.Fatalf("a network change deletes a link: %s", command)
	}
	host.assertConverged(config.String())

	// So does a change of the file's mode.
	_, resourceGraph := fixtureProgramAndGraph(t, writeEngineConfig(t, config.String()))
	for _, node := range resourceGraph.Nodes {
		if node.Address == netdevWG0 {
			sha, err := desiredContentSHA(node)
			if err != nil {
				t.Fatal(err)
			}
			host.provider.Observed[netdevWG0].Values["sha256"] = sha
		}
	}
	config.mode = "0640"
	host.mustApply(config.String(), recreateReload, reconfigureLAN, reconfigureWG0)
	host.assertConverged(config.String())
}

func TestNetworkdRecreateDoesNotTouchAdoptedLink(t *testing.T) {
	host := newRecreateHost(t)
	config := recreateConfig{mtu0: 1420, mtu1: 1420, metric: 1}.String()
	_, resourceGraph := fixtureProgramAndGraph(t, writeEngineConfig(t, config))
	for _, node := range resourceGraph.Nodes {
		host.provider.Observed[node.Address] = Observed{Exists: true, DesiredDigest: corestate.DesiredDigest(node.Desired)}
	}
	host.mustApply(config)
	host.assertConverged(config)
}

func TestNetworkdRecreateTimeoutResumesOnlyUnfinishedWork(t *testing.T) {
	host := newRecreateHost(t)
	config := recreateConfig{mtu0: 1420, mtu1: 1420, metric: 1}
	host.mustApply(config.String(), recreateReload, recreateWG0, recreateWG1, reconfigureLAN, refreshRoutes)

	config = recreateConfig{mtu0: 1380, mtu1: 1380, metric: 2}
	host.provider.failOperation = recreateWG0
	_, operations, err := host.apply(config.String())
	if err == nil || !strings.Contains(err.Error(), recreateWG0) {
		t.Fatalf("apply error = %v, want the failed wait", err)
	}
	// The missing link does not stop the wait for the other one, but nothing
	// that needs the links runs.
	if want := []string{recreateReload, recreateWG0, recreateWG1}; !slices.Equal(operations, want) {
		t.Fatalf("operations = %q, want %q", operations, want)
	}
	if got := host.pending(netdevWG1); got != nil {
		t.Fatalf("finished recreation is still pending: %q", got)
	}
	if got, want := host.pending(netdevWG0), []string{recreateWG0, reconfigureLAN}; !sameElements(got, want) {
		t.Fatalf("pending = %q, want %q", got, want)
	}

	// check reports the pending activation and does not run it.
	program, resourceGraph := fixtureProgramAndGraph(t, writeEngineConfig(t, config.String()))
	host.provider.Operations = nil
	checked, err := host.engine.Check(context.Background(), program, resourceGraph, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{netdevWG0: ActionUpdate, networkWG0: ActionUpdate}; !reflect.DeepEqual(stepActions(checked), want) {
		t.Fatalf("check steps = %v, want %v", stepActions(checked), want)
	}
	if operationStepFor(checked, recreateWG0) == nil || len(host.provider.Operations) != 0 {
		t.Fatalf("check planned %#v and ran %q", checked.Operations, host.provider.Operations)
	}

	// The retry recreates only the missing link. The script is resumed although
	// only the unchanged network declares it.
	host.provider.failOperation = ""
	plan := host.mustApply(config.String(), recreateReload, recreateWG0, reconfigureLAN, refreshRoutes)
	if command := operationStepFor(plan, recreateReload).Operation.CommandPreview; strings.Contains(command, "wg1") {
		t.Fatalf("the retry deletes a recreated link: %s", command)
	}
	host.assertConverged(config.String())
}

func TestNetworkdRecreateRetriesLaterStepsWithoutDeletingLink(t *testing.T) {
	for _, failed := range []string{reconfigureLAN, refreshRoutes} {
		t.Run(failed, func(t *testing.T) {
			host := newRecreateHost(t)
			config := recreateConfig{mtu0: 1420, mtu1: 1420, metric: 1}.String()
			host.provider.failOperation = failed
			if _, _, err := host.apply(config); err == nil {
				t.Fatal("apply succeeded")
			}
			host.provider.failOperation = ""
			plan, operations, err := host.apply(config)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(operations, failed) || slices.Contains(operations, recreateWG0) || slices.Contains(operations, recreateWG1) {
				t.Fatalf("retry operations = %q", operations)
			}
			if command := operationStepFor(plan, recreateReload).Operation.CommandPreview; strings.Contains(command, "ip link") {
				t.Fatalf("retry deletes a link: %s", command)
			}
			host.assertConverged(config)
		})
	}
}

func TestNetworkdRecreateRetriesFailedReload(t *testing.T) {
	host := newRecreateHost(t)
	config := recreateConfig{mtu0: 1420, mtu1: 1420, metric: 1}.String()
	host.provider.failOperation = recreateReload
	_, operations, err := host.apply(config)
	if err == nil || !slices.Equal(operations, []string{recreateReload}) {
		t.Fatalf("operations = %q, error = %v", operations, err)
	}
	host.provider.failOperation = ""
	host.mustApply(config, recreateReload, recreateWG0, recreateWG1, reconfigureLAN, refreshRoutes)
	host.assertConverged(config)
}

func TestNetworkdRecreateSurvivesInterruptedFileWrite(t *testing.T) {
	host := newRecreateHost(t)
	config := recreateConfig{mtu0: 1420, mtu1: 1420, metric: 1}
	host.mustApply(config.String(), recreateReload, recreateWG0, recreateWG1, reconfigureLAN, refreshRoutes)

	// The file is written, but state still describes the previous one.
	config.mtu0 = 1380
	host.provider.failAfterWrite = netdevWG0
	if _, operations, err := host.apply(config.String()); err == nil || len(operations) != 0 {
		t.Fatalf("operations = %q, error = %v", operations, err)
	}
	host.provider.failAfterWrite = ""
	host.mustApply(config.String(), recreateReload, recreateWG0, reconfigureLAN)
	host.assertConverged(config.String())
}

func TestNetworkdRecreateIgnoresAbsentNetDev(t *testing.T) {
	host := newRecreateHost(t)
	config := func(ensure string) string {
		return fmt.Sprintf(`
host "server1" {
  systemd {
    networkd {
      netdev "10-wg0" {
        ensure = %q
        netdev = {
          Name = "wg0"
          Kind = "wireguard"
        }
        activation {
          recreate = ["wg0"]
        }
      }
    }
  }
}
`, ensure)
	}
	host.mustApply(config("present"), recreateReload, recreateWG0)
	plan := host.mustApply(config("absent"), recreateReload)
	if command := operationStepFor(plan, recreateReload).Operation.CommandPreview; !strings.Contains(command, "ip link delete 'wg0'") {
		t.Fatalf("the link of an absent netdev is kept: %s", command)
	}
}

func sameElements(left, right []string) bool {
	left, right = slices.Clone(left), slices.Clone(right)
	slices.Sort(left)
	slices.Sort(right)
	return slices.Equal(left, right)
}
