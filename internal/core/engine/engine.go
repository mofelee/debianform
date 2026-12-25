package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mofelee/debianform/internal/core/graph"
	"github.com/mofelee/debianform/internal/core/ir"
	coreplan "github.com/mofelee/debianform/internal/core/plan"
	corestate "github.com/mofelee/debianform/internal/core/state"
	"github.com/mofelee/debianform/internal/core/termstyle"
	"golang.org/x/sync/semaphore"
)

const (
	ActionCreate  = "create"
	ActionUpdate  = "update"
	ActionDelete  = "delete"
	ActionDestroy = "destroy"
	ActionAdopt   = "adopt"
	ActionForget  = "forget"
	ActionNoOp    = "no-op"
	ActionRun     = "run"

	defaultLockCleanupTimeout = 10 * time.Second
)

type Backend interface {
	Read(ctx context.Context, host ir.HostSpec) (corestate.State, error)
	Write(ctx context.Context, host ir.HostSpec, st corestate.State) (corestate.State, error)
	Lock(ctx context.Context, host ir.HostSpec, timeout time.Duration) (Lock, error)
}

type Lock interface {
	Unlock(ctx context.Context) error
}

type Provider interface {
	Plan(ctx context.Context, node graph.Node, prior *corestate.Resource) (ProviderPlan, error)
	Apply(ctx context.Context, step Step) (map[string]any, error)
	Destroy(ctx context.Context, step Step) error
	RunOperation(ctx context.Context, operation graph.Operation) (OperationResult, error)
}

type HostPlanner interface {
	PlanHost(ctx context.Context, host ir.HostSpec, nodes []graph.Node, priors map[string]*corestate.Resource) (map[string]ProviderPlan, error)
}

type HostPreflighter interface {
	PreflightHost(ctx context.Context, host ir.HostSpec, nodes []graph.Node) error
}

type ProviderPlan struct {
	Action    string
	Summary   string
	Observed  map[string]any
	Ownership string
}

type planRequest struct {
	node  graph.Node
	order int
}

type Observed struct {
	Exists        bool
	DesiredDigest string
	Values        map[string]any
}

type Options struct {
	Host            string
	LockTimeout     time.Duration
	Parallel        int
	PerHostParallel int
	Progress        io.Writer
	ProgressStyle   termstyle.Options
	// BeforeExecute reviews the locked plan before any state write or provider mutation.
	BeforeExecute func(context.Context, Plan) error
}

type Engine struct {
	Backend  Backend
	Provider Provider
	Now      func() time.Time
}

type Plan struct {
	Steps      []Step
	Operations []OperationStep
	Moves      []corestate.RealizedMove
	Summary    coreplan.Summary
}

type Step struct {
	Address   string
	Host      string
	Action    string
	Summary   string
	Node      graph.Node
	Prior     *corestate.Resource
	Observed  map[string]any
	Ownership string
	Order     int

	// successors are the desired addresses that still manage a forgotten
	// record's remote object.
	successors []string

	// activation lists the networkd operations that must succeed after this
	// step before the resource counts as converged.
	activation []string
}

type OperationStep struct {
	Address          string
	Action           string
	Operation        graph.Operation
	TriggerAddresses []string
	TriggerPaths     []string

	// networkdActivation is set when a triggering resource tracks this operation.
	networkdActivation bool
}

type OperationResult struct {
	Outputs map[string]map[string]any
}

func (e Engine) Plan(ctx context.Context, program *ir.Program, resourceGraph *graph.ResourceGraph, opts Options) (Plan, error) {
	if e.Backend == nil {
		return Plan{}, fmt.Errorf("engine backend is required")
	}
	if e.Provider == nil {
		return Plan{}, fmt.Errorf("engine provider is required")
	}
	if err := validateProgramTargetPlatforms(program, opts); err != nil {
		return Plan{}, err
	}
	if err := resourceGraph.Validate(); err != nil {
		return Plan{}, err
	}
	progress := newProgressLoggerWithStyle(opts.Progress, opts.ProgressStyle)
	hosts := hostsByName(program)
	selectedHosts := selectedProgramHosts(program, opts)
	parallel := boundedHostParallel(opts.Parallel, len(selectedHosts))
	stateByHost, err := e.readStates(ctx, selectedHosts, parallel, progress)
	if err != nil {
		return Plan{}, err
	}
	stateByHost, moves, err := resolveProgramMoves(program, resourceGraph, stateByHost, opts)
	if err != nil {
		return Plan{}, err
	}
	for host, st := range stateByHost {
		stateByHost[host], _ = trackComposeContent(st, host, resourceGraph.Nodes, nil)
	}

	desired := map[string]graph.Node{}
	var nodes []planRequest
	nodesByHost := map[string][]graph.Node{}
	priorsByHost := map[string]map[string]*corestate.Resource{}
	for order, node := range resourceGraph.Nodes {
		if opts.Host != "" && node.Host != opts.Host {
			continue
		}
		desired[node.Address] = node
		host, ok := hosts[node.Host]
		if !ok {
			return Plan{}, fmt.Errorf("%s references unknown host %q", node.Address, node.Host)
		}
		st := stateByHost[host.Name]
		prior := priorResource(st, node.Address)
		nodes = append(nodes, planRequest{node: node, order: order})
		nodesByHost[host.Name] = append(nodesByHost[host.Name], node)
		if priorsByHost[host.Name] == nil {
			priorsByHost[host.Name] = map[string]*corestate.Resource{}
		}
		priorsByHost[host.Name][node.Address] = prior
	}

	transfers := newAddressTransfers()
	for host, hostNodes := range nodesByHost {
		transfers.resolveHost(stateByHost[host], hostNodes)
	}
	for _, item := range nodes {
		if prior, ok := transfers.priors[item.node.Address]; ok {
			priorsByHost[item.node.Host][item.node.Address] = prior
		}
	}

	if err := e.preflightHosts(ctx, selectedHosts, parallel, nodesByHost); err != nil {
		return Plan{}, err
	}

	providerPlans, err := e.planNodes(ctx, selectedHosts, parallel, nodes, nodesByHost, priorsByHost, progress)
	if err != nil {
		return Plan{}, err
	}

	for host, hostNodes := range nodesByHost {
		if err := planComposeContent(hostNodes, providerPlans, priorsByHost[host]); err != nil {
			return Plan{}, err
		}
	}
	activation := newNetworkdActivation(resourceGraph.Operations)
	for host, hostNodes := range nodesByHost {
		if err := activation.plan(hostNodes, providerPlans, priorsByHost[host]); err != nil {
			return Plan{}, err
		}
	}

	changed := map[string]struct{}{}
	steps := []Step{}
	noOp := 0
	for _, item := range nodes {
		node := item.node
		providerPlan := providerPlans[node.Address]
		if providerPlan.Action == "" {
			providerPlan.Action = ActionNoOp
		}
		providerPlan = transfers.applyTo(node, providerPlan)
		if providerPlan.Summary == "" {
			providerPlan.Summary = defaultSummary(providerPlan.Action, node.Summary)
		}
		if destroysResource(providerPlan.Action) && preventsDestroy(node.Lifecycle) {
			return Plan{}, preventDestroyError(node.Address, node.Kind, node.Lifecycle)
		}
		prior := priorsByHost[node.Host][node.Address]
		step := Step{
			Address:   node.Address,
			Host:      node.Host,
			Action:    providerPlan.Action,
			Summary:   providerPlan.Summary,
			Node:      node,
			Prior:     prior,
			Observed:  providerPlan.Observed,
			Ownership: providerPlan.Ownership,
			Order:     item.order,
		}
		if step.Action == ActionNoOp {
			noOp++
		} else {
			steps = append(steps, step)
			if triggersOperation(step.Action) {
				changed[step.Address] = struct{}{}
			}
		}
	}

	orphaned, err := orphanSteps(stateByHost, desired, transfers, opts)
	if err != nil {
		return Plan{}, err
	}
	steps = append(steps, orphaned...)
	operations := operationSteps(activation.operations(resourceGraph.Operations), changed, stepByAddress(steps), opts)
	operations = activation.adapt(operations, resourceGraph.Operations)
	activation.track(steps, operations)
	sortSteps(steps)
	sortOperationSteps(operations)

	return Plan{
		Steps:      steps,
		Operations: operations,
		Moves:      moves,
		Summary:    summarize(steps, operations, noOp, len(moves)),
	}, nil
}

// Check computes a read-only plan while holding every selected host's state lock.
func (e Engine) Check(ctx context.Context, program *ir.Program, resourceGraph *graph.ResourceGraph, opts Options) (Plan, error) {
	progress := newProgressLoggerWithStyle(opts.Progress, opts.ProgressStyle)
	selectedHosts := selectedProgramHosts(program, opts)
	parallel := boundedHostParallel(opts.Parallel, len(selectedHosts))
	return e.withHostLocks(ctx, selectedHosts, parallel, opts, progress, func(ctx context.Context) (Plan, error) {
		return e.Plan(ctx, program, resourceGraph, opts)
	})
}

func (e Engine) planNodes(ctx context.Context, hosts []ir.HostSpec, parallel int, nodes []planRequest, nodesByHost map[string][]graph.Node, priorsByHost map[string]map[string]*corestate.Resource, progress *progressLogger) (map[string]ProviderPlan, error) {
	plans := map[string]ProviderPlan{}
	if planner, ok := e.Provider.(HostPlanner); ok {
		return e.planNodesByHost(ctx, hosts, parallel, planner, nodesByHost, priorsByHost, progress)
	}
	for _, item := range nodes {
		node := item.node
		priors := priorsByHost[node.Host]
		prior := priors[node.Address]
		task := progress.Start(node.Host, "inspect", node.Address, node.Summary)
		callCtx := WithRemoteCallContext(ctx, RemoteCallContext{
			Phase:   "plan inspect",
			Address: node.Address,
			Action:  "inspect",
			Summary: node.Summary,
		})
		providerPlan, err := e.Provider.Plan(callCtx, node, prior)
		if err != nil {
			task.Done(err)
			return nil, err
		}
		task.Done(nil)
		plans[node.Address] = providerPlan
	}
	return plans, nil
}

func (e Engine) preflightHosts(ctx context.Context, hosts []ir.HostSpec, parallel int, nodesByHost map[string][]graph.Node) error {
	preflighter, ok := e.Provider.(HostPreflighter)
	if !ok {
		return nil
	}
	return runHosts(ctx, hosts, parallel, func(ctx context.Context, host ir.HostSpec) error {
		nodes := nodesByHost[host.Name]
		if len(nodes) == 0 {
			return nil
		}
		return preflighter.PreflightHost(ctx, host, nodes)
	})
}

func (e Engine) Apply(ctx context.Context, program *ir.Program, resourceGraph *graph.ResourceGraph, opts Options) (Plan, error) {
	if err := validateProgramTargetPlatforms(program, opts); err != nil {
		return Plan{}, err
	}
	progress := newProgressLoggerWithStyle(opts.Progress, opts.ProgressStyle)
	hosts := hostsByName(program)
	selectedHosts := selectedProgramHosts(program, opts)
	parallel := boundedHostParallel(opts.Parallel, len(selectedHosts))
	applyOpts := opts
	if applyOpts.Parallel < 1 {
		applyOpts.Parallel = parallel
	}
	return e.withHostLocks(ctx, selectedHosts, parallel, opts, progress, func(ctx context.Context) (Plan, error) {
		plan, err := e.Plan(ctx, program, resourceGraph, applyOpts)
		if err != nil {
			return Plan{}, err
		}
		if err := ctx.Err(); err != nil {
			return plan, err
		}
		if applyOpts.BeforeExecute != nil {
			if err := applyOpts.BeforeExecute(ctx, plan); err != nil {
				return plan, err
			}
		}
		if err := ctx.Err(); err != nil {
			return plan, err
		}
		states, err := e.prepareHostStates(ctx, program, resourceGraph, applyOpts, plan)
		if err != nil {
			return plan, err
		}
		if len(plan.Steps) == 0 && len(plan.Operations) == 0 {
			return plan, nil
		}

		waves, err := executionWaves(resourceGraph, plan)
		if err != nil {
			return plan, err
		}
		if err := e.runExecutionWaves(ctx, hosts, states, waves, applyOpts); err != nil {
			return plan, err
		}
		return plan, nil
	})
}

func (e Engine) withHostLocks(
	ctx context.Context,
	hosts []ir.HostSpec,
	parallel int,
	opts Options,
	progress *progressLogger,
	fn func(context.Context) (Plan, error),
) (result Plan, resultErr error) {
	locks, err := e.lockHosts(ctx, hosts, parallel, opts, progress)
	if err != nil {
		return Plan{}, err
	}
	leaseMonitor := newLockLeaseMonitor(ctx, locks)
	cleanupParent := ctx
	defer func() {
		unlockErr := unlockHosts(cleanupParent, locks)
		leaseErr := leaseMonitor.stop()
		if leaseErr != nil && errors.Is(unlockErr, leaseErr) {
			leaseErr = nil
		}
		resultErr = errors.Join(resultErr, leaseErr, unlockErr)
	}()
	return fn(leaseMonitor.context())
}

func (e Engine) prepareHostStates(ctx context.Context, program *ir.Program, resourceGraph *graph.ResourceGraph, opts Options, approved Plan) (map[string]corestate.State, error) {
	if program == nil {
		return map[string]corestate.State{}, nil
	}
	progress := newProgressLoggerWithStyle(opts.Progress, opts.ProgressStyle)
	hosts := selectedProgramHosts(program, opts)
	parallel := boundedHostParallel(opts.Parallel, len(hosts))
	prepared := make(map[string]corestate.State, len(hosts))
	var mu sync.Mutex
	err := runHosts(ctx, hosts, parallel, func(ctx context.Context, host ir.HostSpec) error {
		task := progress.Start(host.Name, "prepare state", "", "")
		st, err := e.Backend.Read(ctx, host)
		if err != nil {
			task.Done(err)
			return err
		}
		st, err = corestate.Normalize(st, host.Name)
		if err != nil {
			task.Done(err)
			return err
		}
		moveResult, err := resolveHostMoves(st, host, resourceGraph)
		if err != nil {
			task.Done(err)
			return err
		}
		if err := verifyApprovedHostMoves(host.Name, approved.Moves, moveResult.Moves); err != nil {
			task.Done(err)
			return err
		}
		st = moveResult.State
		var dependenciesChanged bool
		st, dependenciesChanged = reconcileStateDependencies(st, host.Name, resourceGraph, transferTargets(approved))
		var composeChanged bool
		st, composeChanged = trackComposeContent(st, host.Name, resourceGraph.Nodes, convergingComposeProjects(approved))
		activationChanged := trackNetworkdActivation(st, host.Name, approved)
		write := len(moveResult.Moves) > 0 || dependenciesChanged || composeChanged || activationChanged
		if hasHostFacts(host.Facts) {
			facts := host.Facts
			st.Facts = &facts
			write = true
		}
		if err := ctx.Err(); err != nil {
			task.Done(err)
			return err
		}
		if write {
			st, err = e.Backend.Write(ctx, host, st)
			if err != nil {
				task.Done(err)
				return err
			}
		}
		mu.Lock()
		prepared[host.Name] = st
		mu.Unlock()
		task.Done(nil)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return prepared, nil
}

// transferTargets lists addresses that this apply will add to state from an
// existing record, so dependencies on them are not dropped as untracked.
func transferTargets(plan Plan) map[string]bool {
	targets := map[string]bool{}
	for _, step := range plan.Steps {
		for _, successor := range step.successors {
			targets[successor] = true
		}
	}
	return targets
}

func reconcileStateDependencies(st corestate.State, host string, resourceGraph *graph.ResourceGraph, incoming map[string]bool) (corestate.State, bool) {
	changed := false
	for _, node := range resourceGraph.Nodes {
		if node.Host != host {
			continue
		}
		resource, exists := st.Resources[node.Address]
		if !exists {
			continue
		}
		dependsOn := trackedStateDependencies(node.DependsOn, st.Resources, incoming)
		if slices.Equal(resource.DependsOn, dependsOn) {
			continue
		}
		resource.DependsOn = dependsOn
		st.Resources[node.Address] = resource
		changed = true
	}
	return st, changed
}

func trackedStateDependencies(dependencies []string, resources map[string]corestate.Resource, incoming map[string]bool) []string {
	out := make([]string, 0, len(dependencies))
	for _, dependency := range dependencies {
		if _, exists := resources[dependency]; exists || incoming[dependency] {
			out = append(out, dependency)
		}
	}
	return out
}

func hasHostFacts(facts ir.HostFacts) bool {
	return facts.System.Hostname != "" ||
		facts.System.Distribution != "" ||
		facts.System.Version != "" ||
		facts.System.Architecture != "" ||
		facts.System.Codename != "" ||
		facts.System.DetectedAt != ""
}

func validateProgramTargetPlatforms(program *ir.Program, opts Options) error {
	for _, host := range selectedProgramHosts(program, opts) {
		system := host.Facts.System
		if system.Distribution == "" && system.Version == "" {
			continue
		}
		if system.Distribution == "" || system.Version == "" || system.Architecture == "" || system.Codename == "" {
			return fmt.Errorf(
				"host %q has incomplete target platform facts distribution=%q version=%q codename=%q architecture=%q",
				host.Name,
				system.Distribution,
				system.Version,
				system.Codename,
				system.Architecture,
			)
		}
		if err := ir.ValidateTargetPlatform(system.Distribution, system.Version, system.Architecture, system.Codename); err != nil {
			return fmt.Errorf("host %q: %w", host.Name, err)
		}
	}
	return nil
}

func selectedProgramHosts(program *ir.Program, opts Options) []ir.HostSpec {
	if program == nil {
		return nil
	}
	hosts := make([]ir.HostSpec, 0, len(program.Hosts))
	for _, host := range program.Hosts {
		if opts.Host != "" && host.Name != opts.Host {
			continue
		}
		hosts = append(hosts, host)
	}
	return hosts
}

func (e Engine) readStates(ctx context.Context, hosts []ir.HostSpec, parallel int, progress *progressLogger) (map[string]corestate.State, error) {
	states := map[string]corestate.State{}
	var mu sync.Mutex
	err := runHosts(ctx, hosts, parallel, func(ctx context.Context, host ir.HostSpec) error {
		task := progress.Start(host.Name, "read state", "", "")
		st, err := e.Backend.Read(ctx, host)
		if err != nil {
			task.Done(err)
			return err
		}
		st, err = corestate.Normalize(st, host.Name)
		if err != nil {
			task.Done(err)
			return err
		}
		task.Done(nil)
		mu.Lock()
		states[host.Name] = st
		mu.Unlock()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return states, nil
}

func resolveProgramMoves(program *ir.Program, resourceGraph *graph.ResourceGraph, states map[string]corestate.State, opts Options) (map[string]corestate.State, []corestate.RealizedMove, error) {
	resolved := make(map[string]corestate.State, len(states))
	moves := make([]corestate.RealizedMove, 0)
	for _, host := range selectedProgramHosts(program, opts) {
		st, ok := states[host.Name]
		if !ok {
			return nil, nil, fmt.Errorf("state for selected host %q was not read", host.Name)
		}
		result, err := resolveHostMoves(st, host, resourceGraph)
		if err != nil {
			return nil, nil, err
		}
		resolved[host.Name] = result.State
		moves = append(moves, result.Moves...)
	}
	sortRealizedMoves(moves)
	return resolved, moves, nil
}

func resolveHostMoves(st corestate.State, host ir.HostSpec, resourceGraph *graph.ResourceGraph) (corestate.MoveResult, error) {
	desiredComponents := make(map[string]bool, len(host.Components))
	for _, component := range host.Components {
		desiredComponents[fmt.Sprintf("host.%s.components.%s", host.Name, component.Name)] = true
	}
	targets := map[string]corestate.MoveTarget{}
	if resourceGraph != nil {
		for _, node := range resourceGraph.Nodes {
			if node.Host != host.Name {
				continue
			}
			targets[node.Address] = corestate.MoveTarget{ProviderAddress: node.ProviderAddress, Desired: node.Desired}
		}
		for _, operation := range resourceGraph.Operations {
			if operation.Host != host.Name || operation.ScriptPayload == nil {
				continue
			}
			for _, output := range operation.ScriptPayload.Outputs {
				node, ok := scriptOutputNodeForOperation(operation, output.Address)
				if !ok {
					continue
				}
				targets[node.Address] = corestate.MoveTarget{ProviderAddress: node.ProviderAddress, Desired: node.Desired}
			}
		}
	}
	return corestate.ResolveMoves(st, host.Moves, desiredComponents, targets)
}

func verifyApprovedHostMoves(host string, approved, realized []corestate.RealizedMove) error {
	want := make([]corestate.RealizedMove, 0)
	for _, move := range approved {
		if move.Host == host {
			want = append(want, move)
		}
	}
	got := append([]corestate.RealizedMove(nil), realized...)
	sortRealizedMoves(want)
	sortRealizedMoves(got)
	if len(want) != len(got) {
		return fmt.Errorf("approved state moves for host %q changed before persistence: approved %d, resolved %d", host, len(want), len(got))
	}
	for i := range want {
		if want[i] != got[i] {
			return fmt.Errorf("approved state moves for host %q changed before persistence: approved %s -> %s, resolved %s -> %s", host, want[i].From, want[i].To, got[i].From, got[i].To)
		}
	}
	return nil
}

func sortRealizedMoves(moves []corestate.RealizedMove) {
	sort.SliceStable(moves, func(i, j int) bool {
		if moves[i].Host != moves[j].Host {
			return moves[i].Host < moves[j].Host
		}
		if moves[i].From != moves[j].From {
			return moves[i].From < moves[j].From
		}
		return moves[i].To < moves[j].To
	})
}

func (e Engine) planNodesByHost(ctx context.Context, hosts []ir.HostSpec, parallel int, planner HostPlanner, nodesByHost map[string][]graph.Node, priorsByHost map[string]map[string]*corestate.Resource, progress *progressLogger) (map[string]ProviderPlan, error) {
	plans := map[string]ProviderPlan{}
	var mu sync.Mutex
	err := runHosts(ctx, hosts, parallel, func(ctx context.Context, host ir.HostSpec) error {
		nodes := nodesByHost[host.Name]
		if len(nodes) == 0 {
			return nil
		}
		task := progress.Start(host.Name, "inspect", fmt.Sprintf("%d resource(s)", len(nodes)), "")
		callCtx := WithRemoteCallContext(ctx, RemoteCallContext{
			Phase:   "plan inspect",
			Action:  "inspect",
			Summary: fmt.Sprintf("%d resource(s)", len(nodes)),
		})
		hostPlans, err := planner.PlanHost(callCtx, host, nodes, priorsByHost[host.Name])
		if err != nil {
			task.Done(err)
			return err
		}
		task.Done(nil)
		mu.Lock()
		for address, plan := range hostPlans {
			plans[address] = plan
		}
		mu.Unlock()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return plans, nil
}

type heldLock struct {
	host ir.HostSpec
	lock Lock
}

type renewableLockLease interface {
	Lost() <-chan struct{}
	Err() error
}

type lockLeaseMonitor struct {
	ctx    context.Context
	cancel context.CancelFunc
	leases []renewableLockLease
	wg     sync.WaitGroup

	mu  sync.Mutex
	err error
}

func newLockLeaseMonitor(ctx context.Context, locks []heldLock) *lockLeaseMonitor {
	monitorCtx, cancel := context.WithCancel(ctx)
	monitor := &lockLeaseMonitor{ctx: monitorCtx, cancel: cancel}
	for _, held := range locks {
		lease, ok := held.lock.(renewableLockLease)
		if !ok {
			continue
		}
		monitor.leases = append(monitor.leases, lease)
		monitor.wg.Add(1)
		go func() {
			defer monitor.wg.Done()
			select {
			case <-lease.Lost():
				monitor.record(lease.Err())
			case <-monitorCtx.Done():
			}
		}()
	}
	return monitor
}

func (m *lockLeaseMonitor) context() context.Context {
	return m.ctx
}

func (m *lockLeaseMonitor) record(err error) {
	if err == nil {
		err = fmt.Errorf("state lock lease was lost")
	}
	m.mu.Lock()
	if m.err == nil {
		m.err = err
	}
	m.mu.Unlock()
	m.cancel()
}

func (m *lockLeaseMonitor) stop() error {
	m.cancel()
	m.wg.Wait()
	for _, lease := range m.leases {
		if err := lease.Err(); err != nil {
			m.record(err)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.err
}

func (e Engine) lockHosts(ctx context.Context, hosts []ir.HostSpec, parallel int, opts Options, progress *progressLogger) ([]heldLock, error) {
	locks := make([]heldLock, 0, len(hosts))
	var mu sync.Mutex
	err := runHosts(ctx, hosts, parallel, func(ctx context.Context, host ir.HostSpec) error {
		task := progress.Start(host.Name, "lock state", "", "")
		lock, err := e.Backend.Lock(ctx, host, opts.LockTimeout)
		if err != nil {
			task.Done(err)
			return err
		}
		task.Done(nil)
		mu.Lock()
		locks = append(locks, heldLock{host: host, lock: lock})
		mu.Unlock()
		return nil
	})
	if err != nil {
		rollbackErr := unlockHosts(ctx, locks)
		return nil, errors.Join(err, rollbackErr)
	}
	return locks, nil
}

func unlockHosts(ctx context.Context, locks []heldLock) error {
	return unlockHostsWithTimeout(ctx, locks, defaultLockCleanupTimeout)
}

func unlockHostsWithTimeout(parent context.Context, locks []heldLock, timeout time.Duration) error {
	if parent == nil {
		parent = context.Background()
	}
	base := context.WithoutCancel(parent)
	errs := make([]error, 0, len(locks))
	for i := len(locks) - 1; i >= 0; i-- {
		cleanupCtx, cancel := context.WithTimeout(base, timeout)
		err := locks[i].lock.Unlock(cleanupCtx)
		cancel()
		if err != nil {
			errs = append(errs, fmt.Errorf("unlock state for host %q: %w", locks[i].host.Name, err))
		}
	}
	return errors.Join(errs...)
}

func runHosts(ctx context.Context, hosts []ir.HostSpec, parallel int, fn func(context.Context, ir.HostSpec) error) error {
	if len(hosts) == 0 {
		return nil
	}
	if parallel < 1 {
		parallel = len(hosts)
	}
	if parallel > len(hosts) {
		parallel = len(hosts)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	hostCh := make(chan ir.HostSpec)
	errCh := make(chan error, len(hosts))
	var wg sync.WaitGroup
	for i := 0; i < parallel; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for host := range hostCh {
				if err := fn(ctx, host); err != nil {
					errCh <- err
					cancel()
				}
			}
		}()
	}
sendHosts:
	for _, host := range hosts {
		select {
		case <-ctx.Done():
			break sendHosts
		case hostCh <- host:
		}
	}
	close(hostCh)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return nil
}

func (e Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func Compare(node graph.Node, prior *corestate.Resource, observed Observed) ProviderPlan {
	desiredDigest := corestate.DesiredDigest(node.Desired)
	ownership := "managed"
	observedValues := observed.Values
	if observedValues == nil {
		observedValues = map[string]any{}
	}
	if observed.DesiredDigest != "" {
		observedValues = cloneMap(observedValues)
		observedValues["desired_digest"] = observed.DesiredDigest
	}
	if desiredEnsureAbsent(node) {
		if observed.Exists {
			return ProviderPlan{Action: ActionDelete, Summary: "delete " + node.Kind + " " + identity(node), Observed: observedValues, Ownership: ownership}
		}
		return ProviderPlan{Action: ActionNoOp, Summary: "already absent " + node.Kind + " " + identity(node), Observed: observedValues, Ownership: ownership}
	}
	if !observed.Exists {
		return ProviderPlan{Action: ActionCreate, Summary: "create " + node.Kind + " " + identity(node), Observed: observedValues, Ownership: ownership}
	}
	if observed.DesiredDigest == desiredDigest {
		if prior == nil {
			observedValues = completeChangeActionOnAdopt(node, prior, observedValues)
			return ProviderPlan{Action: ActionAdopt, Summary: "adopt existing " + node.Kind + " " + identity(node), Observed: observedValues, Ownership: "adopted"}
		}
		if changeActionCompletionPending(node, prior) {
			return ProviderPlan{Action: ActionUpdate, Summary: "retry " + stringDesired(node, "change_action") + " after updating " + identity(node), Observed: observedValues, Ownership: prior.Ownership}
		}
		return ProviderPlan{Action: ActionNoOp, Summary: "no changes for " + node.Kind + " " + identity(node), Observed: observedValues, Ownership: prior.Ownership}
	}
	if prior != nil && prior.DesiredDigest != "" && observed.DesiredDigest != prior.DesiredDigest {
		return ProviderPlan{Action: ActionUpdate, Summary: "repair drift for " + node.Kind + " " + identity(node), Observed: observedValues, Ownership: prior.Ownership}
	}
	return ProviderPlan{Action: ActionUpdate, Summary: "update " + node.Kind + " " + identity(node), Observed: observedValues, Ownership: ownership}
}

func (p Plan) Document(opts coreplan.Options) coreplan.Document {
	moves := make([]coreplan.Move, 0, len(p.Moves))
	for _, move := range p.Moves {
		moves = append(moves, coreplan.Move{Host: move.Host, From: move.From, To: move.To})
	}
	changes := make([]coreplan.Change, 0, len(p.Steps))
	for _, step := range p.Steps {
		before := any(step.Observed)
		after := any(step.Node.Desired)
		if step.Prior != nil && (step.Action == ActionDestroy || step.Action == ActionForget) {
			before = step.Prior.Desired
			after = nil
		}
		dependsOn := append([]string(nil), step.Node.ExplicitDependsOn...)
		change := coreplan.Change{
			Host:      step.Host,
			Address:   step.Address,
			Action:    step.Action,
			Summary:   step.Summary,
			Source:    step.Node.Source,
			DependsOn: dependsOn,
			Diff:      coreplan.BuildDiff(step.Action, before, after),
		}
		if diagnostic := deleteDiagnosticForStep(step); diagnostic.Behavior != "" {
			change.DeleteBehavior = diagnostic.Behavior
			change.DeleteNotes = diagnostic.Notes
			change.DeleteRisk = diagnostic.Risk
		}
		if opts.Debug {
			change.ProviderAddress = step.Node.ProviderAddress
			if change.ProviderAddress == "" && step.Prior != nil {
				change.ProviderAddress = step.Prior.ProviderAddress
			}
		}
		changes = append(changes, change)
	}
	operations := make([]coreplan.OperationNode, 0, len(p.Operations))
	for _, step := range p.Operations {
		op := step.Operation
		address := step.Address
		if address == "" {
			address = op.Address
		}
		operations = append(operations, coreplan.OperationNode{
			Host:           op.Host,
			Address:        address,
			Action:         op.Action,
			Summary:        op.Summary,
			DependsOn:      op.DependsOn,
			TriggeredBy:    op.TriggeredBy,
			CommandPreview: op.CommandPreview,
			Source:         op.Source,
		})
	}
	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}
	return coreplan.Document{
		FormatVersion: coreplan.FormatVersion,
		GeneratedAt:   now().UTC().Format(time.RFC3339),
		Command: coreplan.Command{
			File: opts.CommandFile,
			Host: opts.Host,
		},
		Summary:     p.Summary,
		Moves:       moves,
		Changes:     changes,
		Operations:  operations,
		Diagnostics: []coreplan.Diagnostic{},
	}
}

type deleteDiagnostic struct {
	Behavior string
	Notes    []string
	Risk     string
}

func deleteDiagnosticForStep(step Step) deleteDiagnostic {
	if !deleteLikeAction(step.Action) {
		return deleteDiagnostic{}
	}
	if step.Action == ActionForget {
		return deleteDiagnostic{
			Behavior: "forget",
			Notes:    []string{"removes the resource from DebianForm state without modifying the remote resource"},
			Risk:     "low",
		}
	}

	kind, desired := stepDeleteKindAndDesired(step)
	switch kind {
	case "apt_source_file":
		path := stringMapValue(desired, "path")
		if aptSourceOnDestroy(desired) == "restore" {
			return deleteDiagnostic{
				Behavior: "restore-original",
				Notes:    compactNotes("restores the apt source file content saved when DebianForm adopted or last managed it", "path: "+path),
				Risk:     "medium",
			}
		}
		return deleteDiagnostic{
			Behavior: "forget",
			Notes:    compactNotes("keeps the remote apt source file and removes only DebianForm state", "path: "+path),
			Risk:     "low",
		}
	case "sysctl":
		key := stringMapValue(desired, "key")
		return deleteDiagnostic{
			Behavior: "remove-managed-artifact",
			Notes:    compactNotes("removes "+sysctlPath(key), "runtime sysctl value is not restored"),
			Risk:     "medium",
		}
	case "kernel_module":
		name := stringMapValue(desired, "name")
		return deleteDiagnostic{
			Behavior: "external-side-effect",
			Notes:    compactNotes("removes "+modulePath(name), "attempts to unload the kernel module with modprobe -r"),
			Risk:     "high",
		}
	case "apt_signing_key", "component_download", "component_build":
		path := deletePathForKind(kind, desired)
		return deleteDiagnostic{
			Behavior: "remove-managed-artifact",
			Notes:    compactNotes("removes DebianForm-managed artifact", "path: "+path),
			Risk:     "medium",
		}
	case "systemd_unit":
		path := stringMapValue(desired, "path")
		return deleteDiagnostic{
			Behavior: "external-side-effect",
			Notes:    compactNotes("removes systemd unit file", "path: "+path, "runs systemctl daemon-reload"),
			Risk:     "high",
		}
	case "nftables_file":
		path := stringMapValue(desired, "path")
		return deleteDiagnostic{
			Behavior: "external-side-effect",
			Notes:    compactNotes("removes nftables file", "path: "+path, "may trigger nftables validate or activate operations"),
			Risk:     "high",
		}
	case "component_ca_certificate":
		path := stringMapValue(desired, "path")
		return deleteDiagnostic{
			Behavior: "external-side-effect",
			Notes:    compactNotes("removes CA certificate file", "path: "+path, "may trigger update-ca-certificates"),
			Risk:     "high",
		}
	case "user_group_membership":
		return deleteDiagnostic{
			Behavior: "external-side-effect",
			Notes:    compactNotes("removes user from supplementary group", "existing login sessions may keep old group membership"),
			Risk:     "medium",
		}
	case "service":
		name := stringMapValue(desired, "name")
		return deleteDiagnostic{
			Behavior: "external-side-effect",
			Notes:    compactNotes("disables and stops the service when destroying the managed service resource", "service: "+name),
			Risk:     "high",
		}
	case "docker_package_conflicts", "package", "file", "secret", "directory", "group", "user", "ssh_authorized_key", "component_binary", "component_file", "component_archive", "docker_compose_project":
		return destructiveDeleteDiagnostic(kind, desired)
	case "networkd_netdev":
		path := stringMapValue(desired, "path")
		name := stringMapValue(desired, "name")
		return deleteDiagnostic{
			Behavior: "external-side-effect",
			Notes:    compactNotes("removes systemd-networkd netdev file", "path: "+path, "reloads systemd-networkd", "removes runtime netdev", "netdev: "+name),
			Risk:     "high",
		}
	case "networkd_network":
		path := stringMapValue(desired, "path")
		return deleteDiagnostic{
			Behavior: "external-side-effect",
			Notes:    compactNotes("removes systemd-networkd file", "path: "+path),
			Risk:     "high",
		}
	default:
		return deleteDiagnostic{
			Behavior: "unknown",
			Notes:    compactNotes("provider has not declared precise delete behavior for resource kind " + kind),
			Risk:     "unknown",
		}
	}
}

func deleteLikeAction(action string) bool {
	switch action {
	case ActionDelete, ActionDestroy, ActionForget:
		return true
	default:
		return false
	}
}

func stepDeleteKindAndDesired(step Step) (string, map[string]any) {
	if step.Prior != nil && (step.Action == ActionDestroy || step.Action == ActionForget) {
		return step.Prior.Kind, step.Prior.Desired
	}
	return step.Node.Kind, step.Node.Desired
}

func deletePathForKind(kind string, desired map[string]any) string {
	if kind == "component_build" {
		return stringMapValue(desired, "output_path")
	}
	return stringMapValue(desired, "path")
}

func destructiveDeleteDiagnostic(kind string, desired map[string]any) deleteDiagnostic {
	switch kind {
	case "docker_package_conflicts":
		return deleteDiagnostic{
			Behavior: "destructive",
			Notes:    []string{"removes installed Docker conflict packages and does not reinstall them later"},
			Risk:     "high",
		}
	case "package":
		return deleteDiagnostic{
			Behavior: "destructive",
			Notes:    compactNotes("removes package with apt-get remove", "package: "+stringMapValue(desired, "name")),
			Risk:     "high",
		}
	case "file":
		return deleteDiagnostic{
			Behavior: "destructive",
			Notes:    compactNotes("removes file and does not restore previous content", "path: "+stringMapValue(desired, "path")),
			Risk:     "high",
		}
	case "secret":
		return deleteDiagnostic{
			Behavior: "destructive",
			Notes:    compactNotes("removes secret file and does not store or restore secret plaintext", "path: "+stringMapValue(desired, "path")),
			Risk:     "high",
		}
	case "directory", "component_archive":
		return deleteDiagnostic{
			Behavior: "destructive",
			Notes:    compactNotes("removes directory recursively and cannot restore its contents", "path: "+stringMapValue(desired, "path")),
			Risk:     "high",
		}
	case "group":
		return deleteDiagnostic{
			Behavior: "destructive",
			Notes:    compactNotes("deletes group and does not restore previous membership", "group: "+stringMapValue(desired, "name")),
			Risk:     "high",
		}
	case "user":
		return deleteDiagnostic{
			Behavior: "destructive",
			Notes:    compactNotes("deletes user and does not restore previous account state", "user: "+stringMapValue(desired, "name")),
			Risk:     "high",
		}
	case "ssh_authorized_key":
		return deleteDiagnostic{
			Behavior: "destructive",
			Notes:    compactNotes("removes authorized key from the user's authorized_keys file", "user: "+stringMapValue(desired, "user")),
			Risk:     "high",
		}
	case "component_binary", "component_file":
		return deleteDiagnostic{
			Behavior: "destructive",
			Notes:    compactNotes("removes installed component artifact", "path: "+stringMapValue(desired, "path")),
			Risk:     "high",
		}
	case "docker_compose_project":
		return deleteDiagnostic{
			Behavior: "destructive",
			Notes:    compactNotes("runs docker compose down for the project", "project: "+stringMapValue(desired, "project"), "does not restore previous compose project state"),
			Risk:     "high",
		}
	default:
		return deleteDiagnostic{
			Behavior: "destructive",
			Notes:    compactNotes("removes remote resource managed by DebianForm", "kind: "+kind),
			Risk:     "high",
		}
	}
}

func compactNotes(notes ...string) []string {
	out := make([]string, 0, len(notes))
	for _, note := range notes {
		note = strings.TrimSpace(note)
		if note == "" || strings.HasSuffix(note, ": ") || strings.HasSuffix(note, ":") {
			continue
		}
		out = append(out, note)
	}
	return out
}

func priorResource(st corestate.State, address string) *corestate.Resource {
	if prior, ok := st.Resources[address]; ok {
		return &prior
	}
	return nil
}

func orphanSteps(states map[string]corestate.State, desired map[string]graph.Node, transfers addressTransfers, opts Options) ([]Step, error) {
	var out []Step
	for host, st := range states {
		if opts.Host != "" && host != opts.Host {
			continue
		}
		for address, prior := range st.Resources {
			if _, ok := desired[address]; ok {
				continue
			}
			action := ActionDestroy
			summary := "destroy " + prior.Kind + " " + address
			successors := transfers.successors[address]
			if len(successors) > 0 {
				action = ActionForget
				summary = "forget " + prior.Kind + " " + address + " still managed by " + strings.Join(successors, ", ")
			} else if prior.Ownership == "adopted" {
				action = ActionForget
				summary = "forget adopted " + prior.Kind + " " + address
			} else if forgetOrphan(prior) {
				action = ActionForget
				summary = "forget " + prior.Kind + " " + address
			}
			if action == ActionDestroy && preventsDestroy(prior.Lifecycle) {
				return nil, preventDestroyError(address, prior.Kind, prior.Lifecycle)
			}
			priorCopy := prior
			out = append(out, Step{
				Address:    address,
				Host:       host,
				Action:     action,
				Summary:    summary,
				Prior:      &priorCopy,
				successors: successors,
			})
		}
	}
	return out, nil
}

func forgetOrphan(prior corestate.Resource) bool {
	return prior.Kind == "component_script_output" ||
		prior.Kind == "system_hostname" ||
		prior.Kind == "system_timezone" ||
		prior.Kind == "system_locale" ||
		prior.Kind == "apt_source_file" && stringMapValue(prior.Desired, "on_destroy") == "keep"
}

func stepByAddress(steps []Step) map[string]Step {
	out := make(map[string]Step, len(steps))
	for _, step := range steps {
		out[step.Address] = step
	}
	return out
}

func operationSteps(operations []graph.Operation, changed map[string]struct{}, steps map[string]Step, opts Options) []OperationStep {
	var out []OperationStep
	for _, op := range operations {
		if opts.Host != "" && op.Host != opts.Host {
			continue
		}
		var triggered []string
		var triggerPaths []string
		for _, trigger := range op.TriggeredBy {
			if _, ok := changed[trigger]; ok {
				triggered = append(triggered, trigger)
				triggerPaths = append(triggerPaths, operationTriggerPath(steps[trigger]))
			}
		}
		if len(triggered) == 0 {
			continue
		}
		mode := ""
		if op.ScriptPayload != nil {
			mode = op.ScriptPayload.Mode
		}
		if mode == "each" {
			for i, trigger := range triggered {
				out = append(out, OperationStep{
					Address:          operationEachAddress(op.Address, trigger),
					Action:           ActionRun,
					Operation:        operationForTriggers(op, []string{trigger}),
					TriggerAddresses: []string{trigger},
					TriggerPaths:     []string{triggerPaths[i]},
				})
			}
			continue
		}
		out = append(out, OperationStep{
			Address:          op.Address,
			Action:           ActionRun,
			Operation:        operationForTriggers(op, triggered),
			TriggerAddresses: triggered,
			TriggerPaths:     triggerPaths,
		})
	}
	return filterInactiveOperationDependencies(out, operations)
}

func filterInactiveOperationDependencies(steps []OperationStep, operations []graph.Operation) []OperationStep {
	operationAddresses := make(map[string]struct{}, len(operations))
	for _, operation := range operations {
		operationAddresses[operation.Address] = struct{}{}
	}
	active := make(map[string]struct{}, len(steps))
	for _, step := range steps {
		active[step.Operation.Address] = struct{}{}
	}
	for i := range steps {
		dependencies := steps[i].Operation.DependsOn[:0]
		for _, dependency := range steps[i].Operation.DependsOn {
			if _, isOperation := operationAddresses[dependency]; isOperation {
				if _, isActive := active[dependency]; !isActive {
					continue
				}
			}
			dependencies = append(dependencies, dependency)
		}
		steps[i].Operation.DependsOn = dependencies
	}
	return steps
}

func operationForTriggers(op graph.Operation, triggers []string) graph.Operation {
	out := op
	triggerSet := map[string]struct{}{}
	for _, trigger := range op.TriggeredBy {
		triggerSet[trigger] = struct{}{}
	}
	dependsOn := append([]string(nil), triggers...)
	for _, dependency := range op.DependsOn {
		if _, dynamic := triggerSet[dependency]; dynamic {
			continue
		}
		dependsOn = append(dependsOn, dependency)
	}
	out.DependsOn = dedupeOperationDependencies(dependsOn)
	out.TriggeredBy = append([]string(nil), triggers...)
	return out
}

func dedupeOperationDependencies(values []string) []string {
	out := make([]string, 0, len(values))
	seen := map[string]struct{}{}
	for _, value := range values {
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func operationEachAddress(address, trigger string) string {
	return address + ".trigger[" + strconv.Quote(trigger) + "]"
}

func operationTriggerPath(step Step) string {
	if step.Node.Desired != nil {
		if path, ok := step.Node.Desired["path"].(string); ok {
			return path
		}
	}
	if step.Prior != nil && step.Prior.Desired != nil {
		if path, ok := step.Prior.Desired["path"].(string); ok {
			return path
		}
	}
	return ""
}

func summarize(steps []Step, operations []OperationStep, noOp, moves int) coreplan.Summary {
	summary := coreplan.Summary{Move: moves}
	for _, step := range steps {
		switch step.Action {
		case ActionCreate:
			summary.Create++
		case ActionUpdate, ActionAdopt:
			summary.Update++
		case ActionDelete, ActionDestroy, ActionForget:
			summary.Delete++
		case ActionNoOp:
			summary.NoOp++
		}
	}
	summary.NoOp += noOp
	summary.Operations = len(operations)
	return summary
}

func resourceStateForStep(step Step, observed map[string]any, updatedAt string) corestate.Resource {
	ownership := step.Ownership
	if ownership == "" {
		ownership = "managed"
	}
	sanitizedObserved := corestate.SanitizeObserved(observed)
	if sensitive, _ := step.Node.Desired["sensitive"].(bool); sensitive {
		delete(sanitizedObserved, "original_content")
	}
	return corestate.Resource{
		Host:            step.Host,
		Kind:            step.Node.Kind,
		ProviderType:    step.Node.ProviderType,
		ProviderAddress: step.Node.ProviderAddress,
		Ownership:       ownership,
		Lifecycle:       cloneLifecycle(step.Node.Lifecycle),
		Desired:         corestate.SanitizeDesired(step.Node.Desired),
		DesiredDigest:   corestate.DesiredDigest(step.Node.Desired),
		Observed:        sanitizedObserved,
		UpdatedAt:       updatedAt,
		Order:           step.Order,
		DependsOn:       append([]string(nil), step.Node.DependsOn...),
	}
}

func providerNode(node graph.Node) graph.Node {
	if len(node.ProviderPayload) == 0 {
		return node
	}
	if fileContentWriteOnly(node) {
		return node
	}
	out := node
	out.Desired = node.ProviderPayload
	return out
}

func providerStep(step Step) Step {
	step.Node = providerNode(step.Node)
	return step
}

func destroysResource(action string) bool {
	switch action {
	case ActionDelete, ActionDestroy:
		return true
	default:
		return false
	}
}

func preventsDestroy(lifecycle *ir.LifecycleSpec) bool {
	return lifecycle != nil && lifecycle.PreventDestroy
}

func cloneLifecycle(lifecycle *ir.LifecycleSpec) *ir.LifecycleSpec {
	if lifecycle == nil {
		return nil
	}
	copy := *lifecycle
	return &copy
}

func preventDestroyError(address, kind string, lifecycle *ir.LifecycleSpec) error {
	if lifecycle != nil && lifecycle.Source.File != "" {
		return fmt.Errorf("%s:%d:%s: %s %s is protected by lifecycle.prevent_destroy", lifecycle.Source.File, lifecycle.Source.Line, lifecycle.Source.Path, kind, address)
	}
	return fmt.Errorf("%s %s is protected by lifecycle.prevent_destroy", kind, address)
}

func hostsByName(program *ir.Program) map[string]ir.HostSpec {
	out := map[string]ir.HostSpec{}
	if program == nil {
		return out
	}
	for _, host := range program.Hosts {
		out[host.Name] = host
	}
	return out
}

func defaultSummary(action, fallback string) string {
	if fallback == "" {
		return action
	}
	return fallback
}

func triggersOperation(action string) bool {
	switch action {
	case ActionCreate, ActionUpdate, ActionDelete:
		return true
	default:
		return false
	}
}

func sortSteps(steps []Step) {
	sort.SliceStable(steps, func(i, j int) bool {
		if steps[i].Order != steps[j].Order {
			return steps[i].Order < steps[j].Order
		}
		return steps[i].Address < steps[j].Address
	})
}

func sortOperationSteps(steps []OperationStep) {
	sort.SliceStable(steps, func(i, j int) bool {
		left := steps[i].Address
		if left == "" {
			left = steps[i].Operation.Address
		}
		right := steps[j].Address
		if right == "" {
			right = steps[j].Operation.Address
		}
		return left < right
	})
}

func desiredEnsureAbsent(node graph.Node) bool {
	if ensure, ok := node.Desired["ensure"].(string); ok {
		return ensure == "absent"
	}
	return false
}

func identity(node graph.Node) string {
	for _, key := range []string{"name", "path", "output_path", "key", "user"} {
		if value, ok := node.Desired[key].(string); ok && value != "" {
			return value
		}
	}
	return node.Address
}

func cloneMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

type executionItem struct {
	kind         string
	address      string
	host         string
	safeParallel bool
	dependsOn    []string
	step         Step
	operation    OperationStep
}

func activeStepMap(plan Plan) map[string]Step {
	out := map[string]Step{}
	for _, step := range plan.Steps {
		out[step.Address] = step
	}
	return out
}

func activeOperationMap(plan Plan) map[string]OperationStep {
	out := map[string]OperationStep{}
	for _, step := range plan.Operations {
		address := step.Address
		if address == "" {
			address = step.Operation.Address
		}
		step.Address = address
		out[address] = step
	}
	return out
}

func executionWaves(resourceGraph *graph.ResourceGraph, plan Plan) ([][]executionItem, error) {
	active := activeStepMap(plan)
	activeOps := activeOperationMap(plan)

	known := map[string]bool{}
	for _, node := range resourceGraph.Nodes {
		known[node.Address] = true
	}
	for _, op := range resourceGraph.Operations {
		known[op.Address] = true
	}

	activeAddresses := map[string]bool{}
	orphanSteps := []Step{}
	for _, step := range plan.Steps {
		if known[step.Address] {
			activeAddresses[step.Address] = true
		} else {
			orphanSteps = append(orphanSteps, step)
		}
	}
	aliases := map[string]string{}
	dependencyOverrides := activeDependencyOverrides(resourceGraph, active, activeOps)
	for address, step := range activeOps {
		activeAddresses[address] = true
		if address != step.Operation.Address {
			aliases[address] = step.Operation.Address
			dependencyOverrides[address] = append([]string(nil), step.Operation.DependsOn...)
		}
	}

	scheduled, err := resourceGraph.ActiveWavesWithAliases(activeAddresses, aliases, dependencyOverrides)
	if err != nil {
		return nil, err
	}

	waves := make([][]executionItem, 0, len(scheduled)+len(orphanSteps))
	var transferred []executionItem
	if len(orphanSteps) > 0 {
		orphanWaves, err := orphanExecutionWaves(orphanSteps)
		if err != nil {
			return nil, err
		}
		// Records whose object is still managed are dropped only after their
		// successors are stored, so an interrupted apply keeps the ownership.
		for _, orphanWave := range orphanWaves {
			wave := make([]executionItem, 0, len(orphanWave))
			for _, item := range orphanWave {
				if len(item.step.successors) > 0 {
					item.dependsOn = item.step.successors
					transferred = append(transferred, item)
					continue
				}
				wave = append(wave, item)
			}
			if len(wave) > 0 {
				waves = append(waves, wave)
			}
		}
	}
	for _, scheduledWave := range scheduled {
		wave := make([]executionItem, 0, len(scheduledWave))
		for _, item := range scheduledWave {
			if item.Operation {
				opStep := activeOps[item.Address]
				wave = append(wave, executionItem{
					kind:      "operation",
					address:   item.Address,
					host:      item.Host,
					dependsOn: blockingDependencies(opStep, item.DependsOn, activeOps),
					operation: opStep,
				})
				continue
			}
			step := active[item.Address]
			wave = append(wave, executionItem{
				kind:         "resource",
				address:      item.Address,
				host:         step.Host,
				safeParallel: item.SafeParallel,
				dependsOn:    item.DependsOn,
				step:         step,
			})
		}
		waves = append(waves, wave)
	}
	if len(transferred) > 0 {
		waves = append(waves, transferred)
	}
	return waves, nil
}

func activeDependencyOverrides(resourceGraph *graph.ResourceGraph, active map[string]Step, activeOps map[string]OperationStep) map[string][]string {
	overrides := map[string][]string{}
	for address := range active {
		overrides[address] = []string{}
	}
	for _, node := range resourceGraph.Nodes {
		step, enabled := active[node.Address]
		if !enabled {
			continue
		}
		for _, dependency := range node.DependsOn {
			if dependencyStep, activeResource := active[dependency]; activeResource {
				if destroysResource(dependencyStep.Action) {
					overrides[dependency] = append(overrides[dependency], node.Address)
				} else {
					overrides[node.Address] = append(overrides[node.Address], dependency)
				}
				continue
			}
			if _, activeOperation := activeOps[dependency]; activeOperation && !destroysResource(step.Action) {
				overrides[node.Address] = append(overrides[node.Address], dependency)
			}
		}
	}
	for address := range overrides {
		overrides[address] = dedupeOperationDependencies(overrides[address])
	}
	return overrides
}

func orphanExecutionWaves(steps []Step) ([][]executionItem, error) {
	byAddress := make(map[string]Step, len(steps))
	indegree := make(map[string]int, len(steps))
	dependents := make(map[string][]string, len(steps))
	for _, step := range steps {
		byAddress[step.Address] = step
		indegree[step.Address] = 0
	}
	for _, step := range steps {
		if step.Prior == nil {
			continue
		}
		for _, dependency := range step.Prior.DependsOn {
			if _, exists := byAddress[dependency]; !exists {
				continue
			}
			indegree[dependency]++
			dependents[step.Address] = append(dependents[step.Address], dependency)
		}
	}
	ready := make([]Step, 0, len(steps))
	for address, degree := range indegree {
		if degree == 0 {
			ready = append(ready, byAddress[address])
		}
	}
	sortSteps(ready)
	var waves [][]executionItem
	emitted := 0
	for len(ready) > 0 {
		current := ready
		ready = nil
		wave := make([]executionItem, 0, len(current))
		for _, step := range current {
			kind := ""
			if step.Prior != nil {
				kind = step.Prior.Kind
			}
			wave = append(wave, executionItem{
				kind:         "resource",
				address:      step.Address,
				host:         step.Host,
				safeParallel: graph.SafeParallelKind(kind),
				step:         step,
			})
			emitted++
			for _, dependent := range dependents[step.Address] {
				indegree[dependent]--
				if indegree[dependent] == 0 {
					ready = append(ready, byAddress[dependent])
				}
			}
		}
		sortSteps(ready)
		waves = append(waves, wave)
	}
	if emitted != len(steps) {
		return nil, fmt.Errorf("orphan resource dependency cycle detected")
	}
	return waves, nil
}

func (e Engine) runExecutionWaves(ctx context.Context, hosts map[string]ir.HostSpec, states map[string]corestate.State, waves [][]executionItem, opts Options) error {
	parallel := opts.Parallel
	if parallel < 1 {
		parallel = 1
	}
	perHostParallel := opts.PerHostParallel
	if perHostParallel < 1 {
		perHostParallel = 1
	}
	progress := newProgressLoggerWithStyle(opts.Progress, opts.ProgressStyle)

	globalSem := semaphore.NewWeighted(int64(parallel))
	hostSems := map[string]*semaphore.Weighted{}
	statesLock := &sync.Mutex{}
	stateLocks := map[string]*sync.Mutex{}
	for name := range hosts {
		hostSems[name] = semaphore.NewWeighted(int64(perHostParallel))
		stateLocks[name] = &sync.Mutex{}
	}

	failed := map[string]error{}
	blocked := map[string]string{}
	var firstErr error
	for _, wave := range waves {
		runnable := make([]executionItem, 0, len(wave))
		for _, item := range wave {
			if dep := blockedDependency(item.dependsOn, failed, blocked); dep != "" {
				blocked[item.address] = dep
				continue
			}
			runnable = append(runnable, item)
		}
		results := runExecutionWave(ctx, e, hosts, states, statesLock, stateLocks, globalSem, hostSems, perHostParallel, progress, runnable)
		for _, item := range runnable {
			if err := results[item.address]; err != nil {
				failed[item.address] = err
				if firstErr == nil {
					firstErr = err
				}
			}
		}
	}
	return firstErr
}

func runExecutionWave(ctx context.Context, e Engine, hosts map[string]ir.HostSpec, states map[string]corestate.State, statesLock *sync.Mutex, stateLocks map[string]*sync.Mutex, globalSem *semaphore.Weighted, hostSems map[string]*semaphore.Weighted, perHostParallel int, progress *progressLogger, wave []executionItem) map[string]error {
	type result struct {
		address string
		err     error
	}
	results := make(chan result, len(wave))
	var wg sync.WaitGroup
	for _, item := range wave {
		item := item
		wg.Add(1)
		go func() {
			defer wg.Done()
			releaseGlobal, err := acquire(ctx, globalSem, 1)
			if err != nil {
				results <- result{address: item.address, err: err}
				return
			}
			defer releaseGlobal()

			hostSlots := 0
			if item.host != "" {
				hostSlots = 1
				if !item.safeParallel {
					hostSlots = perHostParallel
				}
			}
			releaseHost := func() {}
			if hostSlots > 0 {
				hostSem, ok := hostSems[item.host]
				if !ok {
					results <- result{address: item.address, err: fmt.Errorf("%s references unknown host %q", item.address, item.host)}
					return
				}
				releaseHost, err = acquire(ctx, hostSem, hostSlots)
				if err != nil {
					results <- result{address: item.address, err: err}
					return
				}
				defer releaseHost()
			}

			results <- result{
				address: item.address,
				err:     e.executeItem(ctx, hosts, states, statesLock, stateLocks, progress, item),
			}
		}()
	}
	wg.Wait()
	close(results)

	out := map[string]error{}
	for item := range results {
		out[item.address] = item.err
	}
	return out
}

func (e Engine) executeItem(ctx context.Context, hosts map[string]ir.HostSpec, states map[string]corestate.State, statesLock *sync.Mutex, stateLocks map[string]*sync.Mutex, progress *progressLogger, item executionItem) error {
	switch item.kind {
	case "resource":
		task := progress.Start(item.step.Host, item.step.Action, item.step.Address, item.step.Summary)
		callCtx := WithRemoteCallContext(ctx, RemoteCallContext{onFailurePrompt: task.stopHeartbeat})
		err := e.executeResourceStep(callCtx, hosts, states, statesLock, stateLocks, item.step)
		task.Done(err)
		return err
	case "operation":
		operation := operationWithStepContext(item.operation)
		task := progress.Start(item.host, "run", item.address, operation.Summary)
		action := operation.Action
		if action == "" {
			action = ActionRun
		}
		callCtx := WithRemoteCallContext(ctx, RemoteCallContext{
			Phase:           "run operation",
			Address:         item.address,
			Action:          action,
			Summary:         operation.Summary,
			onFailurePrompt: task.stopHeartbeat,
		})
		result, err := e.Provider.RunOperation(callCtx, operation)
		task.Done(err)
		if err != nil {
			return fmt.Errorf("%s failed: %w", item.address, err)
		}
		if err := e.recordOperationOutputs(callCtx, hosts, states, statesLock, stateLocks, item.operation, result); err != nil {
			return fmt.Errorf("%s failed: %w", item.address, err)
		}
		return nil
	default:
		return fmt.Errorf("%s has unsupported execution item kind %q", item.address, item.kind)
	}
}

func (e Engine) recordOperationOutputs(ctx context.Context, hosts map[string]ir.HostSpec, states map[string]corestate.State, statesLock *sync.Mutex, stateLocks map[string]*sync.Mutex, step OperationStep, result OperationResult) error {
	if len(result.Outputs) == 0 && step.Operation.Completion == nil && !step.networkdActivation {
		return nil
	}
	hostName := step.Operation.Host
	host, ok := hosts[hostName]
	if !ok {
		return fmt.Errorf("%s references unknown host %q", step.Address, hostName)
	}
	now := e.now().UTC().Format(time.RFC3339)
	lock := stateLocks[host.Name]
	lock.Lock()
	defer lock.Unlock()

	statesLock.Lock()
	st := cloneState(states[host.Name])
	statesLock.Unlock()
	for address, observed := range result.Outputs {
		if observed == nil {
			observed = map[string]any{}
		}
		node, ok := scriptOutputNodeForOperation(step.Operation, address)
		if !ok {
			node = graph.Node{
				Host:            host.Name,
				Address:         address,
				Kind:            "component_script_output",
				Desired:         map[string]any{"path": stringMapValue(observed, "path")},
				ProviderType:    "component_script_output",
				ProviderAddress: "component_script_output." + address,
			}
		}
		st.Resources[address] = resourceStateForStep(Step{
			Address:   address,
			Host:      host.Name,
			Action:    ActionUpdate,
			Node:      node,
			Observed:  observed,
			Ownership: "managed",
		}, observed, now)
	}
	if completion := step.Operation.Completion; completion != nil {
		resource, ok := st.Resources[completion.ResourceAddress]
		if !ok {
			return fmt.Errorf("%s completion resource %q is missing from state", step.Address, completion.ResourceAddress)
		}
		if completion.ObservedField == "" {
			return fmt.Errorf("%s completion observed field is empty", step.Address)
		}
		observed := cloneMap(resource.Observed)
		if observed == nil {
			observed = map[string]any{}
		}
		observed[completion.ObservedField] = resource.DesiredDigest
		resource.Observed = corestate.SanitizeObserved(observed)
		resource.UpdatedAt = now
		st.Resources[completion.ResourceAddress] = resource
	}
	if step.networkdActivation {
		completeNetworkdActivation(st, step, now)
	}
	committed, err := e.Backend.Write(ctx, host, st)
	if err != nil {
		return err
	}
	statesLock.Lock()
	states[host.Name] = committed
	statesLock.Unlock()
	return nil
}

func scriptOutputNodeForOperation(operation graph.Operation, address string) (graph.Node, bool) {
	payload := operation.ScriptPayload
	if payload == nil {
		return graph.Node{}, false
	}
	for _, output := range payload.Outputs {
		if output.Address != address {
			continue
		}
		desired := map[string]any{
			"path":   output.Path,
			"script": payload.Name,
		}
		if payload.ComponentName == "" {
			desired["scope"] = "host"
		} else {
			desired["component"] = payload.ComponentName
		}
		if output.ScriptDigest != "" {
			desired["script_digest"] = output.ScriptDigest
		}
		return graph.Node{
			Host:            operation.Host,
			Address:         address,
			Kind:            "component_script_output",
			Source:          operation.Source,
			Desired:         desired,
			ProviderType:    "component_script_output",
			ProviderAddress: output.ProviderAddress,
		}, true
	}
	return graph.Node{}, false
}

func operationWithStepContext(step OperationStep) graph.Operation {
	operation := step.Operation
	if operation.ScriptPayload != nil {
		payload := *operation.ScriptPayload
		payload.TriggerAddresses = append([]string(nil), step.TriggerAddresses...)
		payload.TriggerPaths = append([]string(nil), step.TriggerPaths...)
		operation.ScriptPayload = &payload
	}
	return operation
}

func (e Engine) executeResourceStep(ctx context.Context, hosts map[string]ir.HostSpec, states map[string]corestate.State, statesLock *sync.Mutex, stateLocks map[string]*sync.Mutex, step Step) error {
	host, ok := hosts[step.Host]
	if !ok {
		return fmt.Errorf("%s references unknown host %q", step.Address, step.Host)
	}

	now := e.now().UTC().Format(time.RFC3339)
	callCtx := WithRemoteCallContext(ctx, RemoteCallContext{
		Phase:   "apply resource",
		Address: step.Address,
		Action:  step.Action,
		Summary: step.Summary,
	})
	var observed map[string]any
	switch step.Action {
	case ActionCreate, ActionUpdate, ActionDelete:
		result, err := e.Provider.Apply(callCtx, providerStep(step))
		if err != nil {
			return fmt.Errorf("%s failed: %w", step.Address, err)
		}
		observed = result
	case ActionDestroy:
		if err := e.Provider.Destroy(callCtx, step); err != nil {
			return fmt.Errorf("%s failed: %w", step.Address, err)
		}
	case ActionAdopt, ActionForget, ActionNoOp:
	default:
		return fmt.Errorf("%s has unsupported action %q", step.Address, step.Action)
	}

	lock := stateLocks[host.Name]
	lock.Lock()
	defer lock.Unlock()

	statesLock.Lock()
	st := cloneState(states[host.Name])
	statesLock.Unlock()
	switch step.Action {
	case ActionCreate, ActionUpdate:
		if step.Node.Kind == "component_script_output" {
			return nil
		}
		if observed == nil {
			observed = step.Observed
		}
		st.Resources[step.Address] = resourceStateForStep(step, withNetworkdActivation(observed, step.activation), now)
	case ActionDelete, ActionDestroy, ActionForget:
		delete(st.Resources, step.Address)
		removeStateDependencyReferences(st.Resources, step.Address)
	case ActionAdopt:
		st.Resources[step.Address] = resourceStateForStep(step, step.Observed, now)
	case ActionNoOp:
		return nil
	}
	committed, err := e.Backend.Write(callCtx, host, st)
	if err != nil {
		return err
	}
	statesLock.Lock()
	states[host.Name] = committed
	statesLock.Unlock()
	return nil
}

func removeStateDependencyReferences(resources map[string]corestate.Resource, removed string) {
	for address, resource := range resources {
		if !slices.Contains(resource.DependsOn, removed) {
			continue
		}
		dependsOn := make([]string, 0, len(resource.DependsOn)-1)
		for _, dependency := range resource.DependsOn {
			if dependency != removed {
				dependsOn = append(dependsOn, dependency)
			}
		}
		resource.DependsOn = dependsOn
		resources[address] = resource
	}
}

func blockedDependency(deps []string, failed map[string]error, blocked map[string]string) string {
	for _, dep := range deps {
		if _, ok := failed[dep]; ok {
			return dep
		}
		if blockedBy, ok := blocked[dep]; ok {
			return blockedBy
		}
	}
	return ""
}

func acquire(ctx context.Context, sem *semaphore.Weighted, slots int) (func(), error) {
	weight := int64(slots)
	if err := sem.Acquire(ctx, weight); err != nil {
		return nil, err
	}
	return func() {
		sem.Release(weight)
	}, nil
}
