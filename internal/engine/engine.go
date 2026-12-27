package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/parameters"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/tracing"
	"github.com/google/uuid"
)

// eagerReadyTimeout bounds how long Deploy waits for a single
// registry.EagerlyReadyNode to call registry.SignalReady before giving up
// on it and proceeding anyway (see flowRuntime.start) - generous enough
// for the synchronous, non-blocking setup (an EventBus subscription) this
// is meant for, but bounded so a node that never signals (a bug, or a
// node that shouldn't have implemented the marker) can't hang Deploy.
const eagerReadyTimeout = 2 * time.Second

// Sentinel errors returned by the engine's flow lifecycle methods. Callers
// (REST/WebSocket handlers) use errors.Is on these to pick a status code
// and a public message, instead of parsing error strings.
var (
	// ErrFlowNotFound means no flow with that ID is known to the engine.
	ErrFlowNotFound = errors.New("flow not found")
	// ErrFlowExists means a flow with that ID already exists.
	ErrFlowExists = errors.New("flow already exists")
	// ErrConflict means an update was based on an older revision of the
	// flow than the current one (someone else changed it meanwhile).
	ErrConflict = errors.New("it was changed meanwhile; reload it")
	// ErrFlowNotDeployed means the flow is known but not currently running.
	ErrFlowNotDeployed = errors.New("flow is not deployed")
	// ErrInvalidFlowID means the ID does not match the allowed pattern.
	ErrInvalidFlowID = errors.New("invalid flow ID")
	// ErrInvalidFlow means the flow definition failed validation.
	ErrInvalidFlow = errors.New("invalid flow")
	// ErrNodeInit means a node could not be initialized from its config.
	ErrNodeInit = errors.New("failed to initialize node")
	// ErrPersist means the state manager could not save or delete a flow.
	// Unlike the other errors it may wrap file system details, so handlers
	// must not echo it to clients verbatim.
	ErrPersist = errors.New("failed to persist flow")
	// ErrSubflowNotFound means no subflow with that ID is known.
	ErrSubflowNotFound = errors.New("subflow not found")
	// ErrSubflowExists means a subflow with that ID already exists.
	ErrSubflowExists = errors.New("subflow already exists")
	// ErrSubflowInUse means the subflow is still placed in a flow or in
	// another subflow and cannot be deleted.
	ErrSubflowInUse = errors.New("subflow is in use")
	// ErrInvalidSubflow means the subflow definition failed validation,
	// including instances that would nest it in itself.
	ErrInvalidSubflow = errors.New("invalid subflow")
	// ErrUnknownContextStore means no context store has that name.
	ErrUnknownContextStore = errors.New("unknown context store")
	// ErrNodeNotFound means no flow holds a node with that ID.
	ErrNodeNotFound = errors.New("node not found")
)

// flowIDPattern is the only shape a flow ID may have. IDs end up in file
// names (internal/state), URLs and log lines, so anything outside this
// alphabet (path separators, dots, whitespace, control characters) is
// rejected before it reaches any of those.
var flowIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// ValidateFlowID reports whether id is a well-formed flow ID.
func ValidateFlowID(id string) error {
	if !flowIDPattern.MatchString(id) && id != SharedFlowID {
		return fmt.Errorf("%w: %q", ErrInvalidFlowID, id)
	}
	return nil
}

// EngineConfig contains configuration options for the FlowEngine.
type EngineConfig struct {
	// MessageBufferSize is how many messages may wait in a deployed flow
	// before its sources wait, or lose messages if the flow says so
	// (FlowConfig.Overflow). See scheduler.go.
	MessageBufferSize int

	// MaxInflightPerFlow bounds how many node executions of one flow may run
	// at the same time; a flow's own FlowConfig.MaxConcurrency, when set,
	// takes precedence. Further messages wait in the flow.
	MaxInflightPerFlow int

	// DefaultTimeout bounds one Receive call. A node that finishes a message
	// asynchronously (registry.Defer) is not bound by it, and one that
	// bounds itself (registry.TimeLimited) may take longer.
	DefaultTimeout time.Duration

	// ContextStores are the named context stores (Node-RED's
	// contextStorage), e.g. "default" in memory and "file" on disk. Nodes
	// pick one per access (flow.get(key, "file"), "#:(file)::key"); a name
	// that is not here falls back to the default store. Nil means a single
	// memory store. The engine owns them: Undeploy flushes, Stop closes them.
	ContextStores map[string]registry.ContextStorage

	// DefaultContextStore names the store behind NodeRuntime.NodeContext,
	// FlowContext and GlobalContext and behind keys without a store name.
	// Empty means "default", or the only store when there is just one.
	DefaultContextStore string

	// Points takes the values nodes write to data points; nil drops them.
	Points registry.PointSink
	// Queues keeps the messages of queue nodes; nil refuses them.
	Queues registry.QueueStorage
	// Notices shows what nodes tell and ask on the dashboards.
	Notices registry.NoticeSink
	// Leads says whether this server may act for its standby group right now.
	// It must not block. Nil: whenever the engine is not passive.
	Leads func() bool
	// Tracer records how messages go through the flows (trace.go); nil: not.
	Tracer *tracing.Tracer
}

// DefaultEngineConfig returns a default EngineConfig.
func DefaultEngineConfig() EngineConfig {
	return EngineConfig{
		MessageBufferSize:  1000,
		MaxInflightPerFlow: 1024,
		DefaultTimeout:     30 * time.Second,
	}
}

// FlowStore persists flow definitions. internal/state implements it on the
// file system; tests use an in-memory one. Other persistent state
// (credentials, context) gets stores of its own next to it, not methods
// here.
type FlowStore interface {
	SaveFlow(flow *Flow) error
	LoadFlow(flowID string) (*Flow, error)
	LoadAllFlows() ([]*Flow, error)
	DeleteFlow(flowID string) error
}

// SubflowStore persists subflow definitions (internal/state.SubflowStore).
type SubflowStore interface {
	SaveSubflow(sf *Subflow) error
	LoadAllSubflows() ([]*Subflow, error)
	DeleteSubflow(id string) error
}

// FlowEngine is the core component that orchestrates flow execution.
//
// It keeps two separate views of every flow:
//
//   - flows holds the editable definition of every flow the engine knows
//     about, deployed or not. This is what the editor reads and mutates
//     (always through engine methods, under mu) and what gets persisted.
//   - active holds the runtime of every deployed flow (runtime.go). Each
//     runtime is built from a snapshot taken at deploy time, so editing a
//     definition never affects the running flow until it is redeployed.
type FlowEngine struct {
	// mu protects flows, active and subflows.
	mu       sync.RWMutex
	flows    map[string]*Flow
	active   map[string]*flowRuntime
	subflows map[string]*Subflow

	// routes is a copy of active that nodes read without mu, for links
	// across flows (links.go).
	routes atomic.Pointer[map[string]*flowRuntime]

	registry     *registry.NodeRegistry
	store        FlowStore
	subflowStore SubflowStore
	deploys      DeployLog       // nil: deployed states are not kept (deploylog.go)
	params       *parameters.Set // of the server (parameters.go)
	config       EngineConfig

	// contexts are the named context stores, defaultContext the one used
	// without a name; globalContext is its global scope.
	contexts       map[string]registry.ContextStorage
	defaultContext registry.ContextStorage
	// defaultContextName is the name of defaultContext.
	defaultContextName string
	globalContext      registry.ContextStore
	// warnedStores remembers unknown store names already logged.
	warnedStores sync.Map

	// ctx is the parent of every flow context; cancelled by Stop.
	ctx    context.Context
	cancel context.CancelFunc
	// running is the context of the flows; passive keeps them from running
	// and is guarded by mu (passive.go).
	running running
	passive atomic.Bool
	// hotShared are the shared nodes that hot flows use, loading the hot flows
	// that are being loaded (passive.go). Guarded by mu.
	hotShared map[string]bool
	loading   []*Flow

	// wg tracks the engine-wide goroutines (event dispatcher, metrics loop).
	wg sync.WaitGroup

	stopMu  sync.Mutex
	stopped bool

	// droppedMessages counts lost messages, see MessagesDropped.
	droppedMessages atomic.Uint64

	// failed keeps failed messages (failed.go).
	failed *failedStore

	// exploring are the instances that look around for the editor (explore.go).
	exploring explorers

	// events fans runtime events out to subscribers (see events.go).
	events *eventHub

	// debugLogs keeps the recent debug sidebar entries per flow.
	debugMu   sync.Mutex
	debugLogs map[string][]DebugEvent

	// nodeStatus keeps the latest reported status per flow and node.
	statusMu   sync.RWMutex
	nodeStatus map[string]map[string]NodeStatus
}

// NewFlowEngine creates a new FlowEngine with the given configuration and registry.
func NewFlowEngine(config EngineConfig, nodeRegistry *registry.NodeRegistry) *FlowEngine {
	defaults := DefaultEngineConfig()
	if config.MaxInflightPerFlow <= 0 {
		config.MaxInflightPerFlow = defaults.MaxInflightPerFlow
	}
	if config.MessageBufferSize <= 0 {
		config.MessageBufferSize = defaults.MessageBufferSize
	}
	if config.DefaultTimeout <= 0 {
		config.DefaultTimeout = defaults.DefaultTimeout
	}

	ctx, cancel := context.WithCancel(context.Background())
	e := &FlowEngine{
		flows:      make(map[string]*Flow),
		active:     make(map[string]*flowRuntime),
		subflows:   make(map[string]*Subflow),
		registry:   nodeRegistry,
		config:     config,
		ctx:        ctx,
		cancel:     cancel,
		events:     newEventHub(),
		failed:     newFailedStore(),
		debugLogs:  make(map[string][]DebugEvent),
		nodeStatus: make(map[string]map[string]NodeStatus),
	}
	e.running.renew(ctx)
	e.initContexts()
	e.initShared()
	return e
}

// GlobalContext returns the global context scope shared by every flow.
func (e *FlowEngine) GlobalContext() registry.ContextStore {
	return e.globalContext
}

// SetFlowStore sets where flow definitions are persisted. Without one the
// engine keeps flows in memory only.
func (e *FlowEngine) SetFlowStore(store FlowStore) {
	e.store = store
}

// Start starts the runtime event dispatcher and the metrics loop. Message
// routing needs no engine-wide goroutines: every deployed flow runs its own
// dispatcher.
func (e *FlowEngine) Start() error {
	e.wg.Add(3)
	go func() {
		defer e.wg.Done()
		e.events.dispatch(e.ctx)
	}()
	go e.metricsLoop()
	go e.failedLoop()
	slog.Info("flow engine started", "maxInflightPerFlow", e.config.MaxInflightPerFlow, "queue", e.config.MessageBufferSize)
	return nil
}

// Stop stops every deployed flow, then the engine goroutines, and waits for
// all of them to finish. Flow definitions keep their persisted status so
// that flows which were running are deployed again on the next start.
func (e *FlowEngine) Stop() error {
	e.stopMu.Lock()
	defer e.stopMu.Unlock()
	if e.stopped {
		return nil
	}
	e.stopped = true

	e.cancel()
	e.exploring.stop()
	e.mu.Lock()
	for id, fr := range e.active {
		if id != SharedFlowID {
			e.stopRuntimeLocked(fr)
		}
	}
	if shared := e.active[SharedFlowID]; shared != nil { // last: the others use it
		e.stopRuntimeLocked(shared)
	}
	e.mu.Unlock()
	close(e.failed.stop)
	e.wg.Wait()
	e.closeContexts()

	slog.Info("flow engine stopped")
	return nil
}

// MessagesDropped returns how many messages were lost since the engine
// started: because a flow was full, or because it stopped (or a node was
// replaced) while they waited.
func (e *FlowEngine) MessagesDropped() uint64 {
	return e.droppedMessages.Load()
}

// inflightLimit is how many node executions of flow may run at once.
func (e *FlowEngine) inflightLimit(flow *Flow) int {
	if flow.Config.MaxConcurrency > 0 {
		return flow.Config.MaxConcurrency
	}
	return e.config.MaxInflightPerFlow
}

// Deploy registers flow as the definition for flow.ID (replacing any
// existing definition with that ID) and deploys it. If the flow is already
// running, the old runtime is stopped first and the new definition takes
// over, so Deploy is also the redeploy operation. The engine takes
// ownership of flow; callers must not mutate it afterwards.
func (e *FlowEngine) Deploy(flow *Flow) error {
	if flow == nil {
		return errors.New("flow is nil")
	}
	if err := errors.Join(ValidateFlowID(flow.ID), notShared(flow.ID)); err != nil {
		return err
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	var previous map[string]map[string]any
	if old, ok := e.flows[flow.ID]; ok {
		previous = e.secretsOf(old)
	}
	e.restoreSecrets(flow, previous)
	if err := e.deployLocked(flow, causeOf(nil)); err != nil {
		return err
	}
	e.flows[flow.ID] = flow
	return nil
}

// DeployFlow deploys (or redeploys) the known flow with the given ID from
// its current definition.
func (e *FlowEngine) DeployFlow(flowID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	def, ok := e.flows[flowID]
	if !ok {
		return fmt.Errorf("%w: %s", ErrFlowNotFound, flowID)
	}
	if flowID == SharedFlowID {
		return e.deploySharedLocked(false, causeOf(nil))
	}
	return e.deployLocked(def, causeOf(nil))
}

// deployLocked validates def, stops a running instance of it if there is
// one, and starts a new runtime from a snapshot of def. Must be called with
// e.mu held. On failure def's status is set to FlowStatusError and the flow
// is left undeployed; on success it is FlowStatusActive. Either way the new
// status is persisted.
func (e *FlowEngine) deployLocked(def *Flow, cause deployCause) error {
	if err := def.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidFlow, err)
	}
	shared, err := e.prepareSharedForLocked(def, cause)
	if err != nil {
		return err
	}

	if old, running := e.active[def.ID]; running {
		slog.Info("redeploying flow", "flow", def.ID)
		e.stopRuntimeLocked(old)
	}
	shared.apply()
	fr, err := e.launchLocked(def, def.Clone(), e.collectSubflowsLocked(def.Nodes))
	if err != nil {
		// The next start tries this draft again, not what ran before.
		e.forgetRunningLocked(def.ID)
		return err
	}
	at := time.Now().UTC()
	e.recordLocked(fr, at, cause)
	e.markDeployedLocked(def, fr, at)
	return nil
}

// launchLocked starts a runtime for def from snapshot. On failure def has
// FlowStatusError; on success the caller marks it as deployed.
func (e *FlowEngine) launchLocked(def, snapshot *Flow, subflows map[string]*Subflow) (*flowRuntime, error) {
	// A fresh runtime starts without statuses from the previous one.
	e.clearNodeStatus(def.ID)

	fr, failedNode, err := e.newFlowRuntime(snapshot, subflows)
	if err != nil {
		def.Status = FlowStatusError
		e.persistLocked(def)
		deployErr := fmt.Errorf("%w %s: %v", ErrNodeInit, failedNode, err)
		e.publishFlowStatus(def, deployErr.Error())
		var name, typ string
		if node, ok := snapshot.Nodes[failedNode]; ok {
			name, typ = node.Name, node.Type
		}
		e.recordDebug(DebugEvent{
			FlowID:   def.ID,
			NodeID:   failedNode,
			NodeName: name,
			NodeType: typ,
			Level:    DebugLevelError,
			Payload:  deployErr.Error(),
		})
		slog.Warn("flow deploy failed", "flow", def.ID, "node", failedNode, "type", typ, "err", err)
		return nil, deployErr
	}

	e.runLocked(fr)
	return fr, nil
}

// runLocked starts a runtime that newFlowRuntime made; none of the same flow
// runs any more.
func (e *FlowEngine) runLocked(fr *flowRuntime) {
	e.clearNodeStatus(fr.id)
	// Context lives on across a redeploy, except that of nodes that are
	// gone, as Node-RED cleans it on every deploy: inside subflow
	// instances that means full IDs, and the flow context of instances
	// that are gone. Stores that persist also drop what nodes removed
	// while the server was down left behind.
	nodes, flows := e.contextIDs(fr.def, fr.subflows)
	e.cleanContexts(fr.id, nodes, flows)
	e.active[fr.id] = fr
	e.warmSharedLocked(fr)
	fr.start()
	e.publishRoutesLocked()
	slog.Info("flow deployed", "flow", fr.id, "nodes", len(fr.nodes()), "connections", len(fr.def.Connections))
}

// stopGrace is how long a stopping flow waits for nodes that do not react to
// their cancelled context. The engine's lock is held meanwhile, so one such
// node must not hold up the API or a shutdown for long. It is longer than
// the exec node waits for the output of a command it killed (5 s).
const stopGrace = 6 * time.Second

// stopTimeout is how long stopping a flow or a node waits for its code.
func (e *FlowEngine) stopTimeout() time.Duration {
	return min(e.config.DefaultTimeout+time.Second, stopGrace)
}

// stopRuntimeLocked stops a runtime and removes it from e.active. Must be
// called with e.mu held. It does not touch the definition's status.
func (e *FlowEngine) stopRuntimeLocked(fr *flowRuntime) {
	// Links stop reaching the flow before it stops.
	delete(e.active, fr.id)
	e.publishRoutesLocked()
	fr.stop(e.stopTimeout())
}

// persistLocked saves def through the flow store, if one is configured.
// Must be called with e.mu held so nothing mutates def while it is
// serialized. Failures are logged and returned.
func (e *FlowEngine) persistLocked(def *Flow) error {
	if e.store == nil {
		return nil
	}
	if err := e.store.SaveFlow(def); err != nil {
		slog.Error("failed to persist flow", "flow", def.ID, "err", err)
		return fmt.Errorf("%w: %v", ErrPersist, err)
	}
	return nil
}

// Undeploy stops a running flow. The definition stays known to the engine
// with status FlowStatusInactive. Undeploying a known flow that is not
// running is a no-op; an unknown flow returns ErrFlowNotFound.
func (e *FlowEngine) Undeploy(flowID string) error {
	if err := notShared(flowID); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	def, known := e.flows[flowID]
	fr, running := e.active[flowID]
	if !known && !running {
		return fmt.Errorf("%w: %s", ErrFlowNotFound, flowID)
	}

	if running {
		e.stopRuntimeLocked(fr)
		e.clearNodeStatus(flowID)
		e.flushContexts()
		slog.Info("flow undeployed", "flow", flowID)
	}
	if known {
		def.Status = FlowStatusInactive
		e.persistLocked(def)
		e.publishFlowStatus(def, "")
	}
	return nil
}

// IsDeployed reports whether the flow is currently running.
func (e *FlowEngine) IsDeployed(flowID string) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	_, running := e.active[flowID]
	return running
}

// InjectMessage hands msg to the input of a node of a running flow, as if a
// wire delivered it (the editor's inject button). The node owns msg
// afterwards.
func (e *FlowEngine) InjectMessage(flowID, nodeID string, msg map[string]any) error {
	e.mu.RLock()
	fr, exists := e.active[flowID]
	started := exists && fr.started
	var node *Node
	if exists {
		node = fr.def.Nodes[nodeID] // fr.def is read under e.mu (partial.go)
	}
	e.mu.RUnlock()
	if !exists {
		return fmt.Errorf("%w: %s", ErrFlowNotDeployed, flowID)
	}

	if node == nil {
		return fmt.Errorf("node %s not found in flow %s", nodeID, flowID)
	} else if node.Disabled {
		return fmt.Errorf("node %s is disabled", nodeID)
	}
	if inst := fr.nodes()[nodeID]; inst == nil || inst.input == nil {
		return fmt.Errorf("node %s has no input", nodeID)
	}
	if !started {
		return ErrPassive
	}
	if msg == nil {
		msg = map[string]any{}
	}
	if !fr.deliver(nodeID, msg, true) {
		return errors.New("flow message queue full")
	}
	return nil
}

// GetFlow returns a copy of a known flow's definition, secrets masked
// (secrets.go). Mutating the copy has no effect on the engine; use
// UpdateFlow for that.
func (e *FlowEngine) GetFlow(flowID string) (*Flow, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	def, exists := e.flows[flowID]
	if !exists {
		return nil, fmt.Errorf("%w: %s", ErrFlowNotFound, flowID)
	}
	return e.maskedClone(def), nil
}

// FlowName returns the name of a flow, without copying its definition.
func (e *FlowEngine) FlowName(flowID string) (string, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	def, ok := e.flows[flowID]
	if !ok {
		return "", false
	}
	return def.Name, true
}

// GetAllFlows returns copies of every known flow definition, deployed or
// not, in a stable order (Order, then creation time, then ID). The shared
// config nodes are not among them; GetFlow(SharedFlowID) returns those.
func (e *FlowEngine) GetAllFlows() []*Flow {
	e.mu.RLock()
	defer e.mu.RUnlock()

	flows := make([]*Flow, 0, len(e.flows))
	for id, def := range e.flows {
		if id != SharedFlowID {
			flows = append(flows, e.maskedClone(def))
		}
	}
	sortFlows(flows)
	return flows
}

// sortFlows puts flows into the order of their tabs.
func sortFlows(flows []*Flow) {
	sort.Slice(flows, func(i, j int) bool {
		if flows[i].Order != flows[j].Order {
			return flows[i].Order < flows[j].Order
		}
		if !flows[i].CreatedAt.Equal(flows[j].CreatedAt) {
			return flows[i].CreatedAt.Before(flows[j].CreatedAt)
		}
		return flows[i].ID < flows[j].ID
	})
}

// nextOrderLocked returns an Order that puts a new flow after every
// existing one. Must be called with e.mu held.
func (e *FlowEngine) nextOrderLocked() int {
	next := 0
	for id, def := range e.flows {
		if id != SharedFlowID && def.Order >= next {
			next = def.Order + 1
		}
	}
	return next
}

// CreateFlow creates and persists a new, undeployed flow. If id is empty a
// UUID-based ID is generated. Returns a copy of the new definition.
func (e *FlowEngine) CreateFlow(id, name, description string) (*Flow, error) {
	if id == "" {
		id = "flow-" + uuid.New().String()
	}
	if err := ValidateFlowID(id); err != nil {
		return nil, err
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	if _, exists := e.flows[id]; exists {
		return nil, fmt.Errorf("%w: %s", ErrFlowExists, id)
	}

	flow := NewFlow(id, name)
	flow.Order = e.nextOrderLocked()
	flow.Description = description

	if err := e.persistLocked(flow); err != nil {
		return nil, err
	}
	e.flows[id] = flow

	slog.Info("flow created", "flow", id, "name", name)
	return flow.Clone(), nil
}

// AddFlow registers an existing, fully populated definition (e.g. an
// imported flow) as a new undeployed flow and persists it. The engine takes
// ownership of flow; callers must not mutate it afterwards.
func (e *FlowEngine) AddFlow(flow *Flow) error {
	if flow == nil {
		return errors.New("flow is nil")
	}
	if err := ValidateFlowID(flow.ID); err != nil {
		return err
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	if _, exists := e.flows[flow.ID]; exists {
		return fmt.Errorf("%w: %s", ErrFlowExists, flow.ID)
	}

	e.restoreSecrets(flow, nil)
	flow.Status = FlowStatusInactive
	if flow.Order == 0 {
		flow.Order = e.nextOrderLocked()
	}
	if err := e.persistLocked(flow); err != nil {
		return err
	}
	e.flows[flow.ID] = flow
	return nil
}

// UpdateFlow applies mutate to the definition of a known flow under the
// engine lock, bumps UpdatedAt, persists the result and returns a copy of
// it. If mutate returns an error nothing is persisted. A running instance of
// the flow is not affected until it is redeployed.
func (e *FlowEngine) UpdateFlow(flowID string, mutate func(*Flow) error) (*Flow, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	def, exists := e.flows[flowID]
	if !exists {
		return nil, fmt.Errorf("%w: %s", ErrFlowNotFound, flowID)
	}

	secrets := e.secretsOf(def)
	var before *Flow
	if flowID == SharedFlowID {
		before = def.Clone()
	}
	if err := mutate(def); err != nil {
		e.restoreSecrets(def, secrets)
		return nil, err
	}
	e.restoreSecrets(def, secrets)
	if before != nil {
		if err := e.checkShared(def); err != nil {
			*def = *before
			return nil, err
		}
		def.Name, def.Order, def.Status, def.DeployedAt = before.Name, before.Order, before.Status, before.DeployedAt
	}
	def.ID = flowID
	def.UpdatedAt = time.Now().UTC()

	if err := e.persistLocked(def); err != nil {
		return nil, err
	}
	return e.maskedClone(def), nil
}

// SetFlowOrder moves a flow's tab. It is not an edit of the definition:
// UpdatedAt (and so the revision and the modified state) stays as it is.
func (e *FlowEngine) SetFlowOrder(flowID string, order int) error {
	if err := notShared(flowID); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	def, exists := e.flows[flowID]
	if !exists {
		return fmt.Errorf("%w: %s", ErrFlowNotFound, flowID)
	}
	def.Order = order
	return e.persistLocked(def)
}

// DeleteFlow stops the flow if it is running and removes its definition
// from the engine and from persistent storage.
func (e *FlowEngine) DeleteFlow(flowID string) error {
	if err := notShared(flowID); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	_, known := e.flows[flowID]
	fr, running := e.active[flowID]
	if !known && !running {
		return fmt.Errorf("%w: %s", ErrFlowNotFound, flowID)
	}

	if running {
		e.stopRuntimeLocked(fr)
	}
	e.deleteContexts(ContextScopeFlow, flowID)
	e.cleanContexts(flowID, nil, nil)
	e.forgetFailed(flowID)
	delete(e.flows, flowID)
	e.clearNodeStatus(flowID)
	e.ClearDebugLog(flowID)
	if e.deploys != nil {
		if err := e.deploys.Delete(flowID); err != nil {
			slog.Error("the deployed states of a deleted flow are still there", "flow", flowID, "err", err)
		}
	}

	if e.store != nil {
		if err := e.store.DeleteFlow(flowID); err != nil && !errors.Is(err, ErrFlowNotFound) {
			slog.Error("failed to delete persisted flow", "flow", flowID, "err", err)
			return fmt.Errorf("%w: %v", ErrPersist, err)
		}
	}

	slog.Info("flow deleted", "flow", flowID)
	return nil
}

// LoadAllFlows loads every persisted flow definition into the engine and
// deploys those that were running when they were last saved, or should have
// been: one whose deploy failed is tried again, since the reason may be gone.
// A flow that fails to deploy is kept as a known flow with status
// FlowStatusError. Flows in held are loaded, but not deployed.
func (e *FlowEngine) LoadAllFlows(held ...string) error {
	if e.store == nil {
		return errors.New("no flow store configured")
	}

	flows, err := e.store.LoadAllFlows()
	if err != nil {
		return fmt.Errorf("failed to load flows: %w", err)
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	for _, flow := range flows { // so that shared nodes start as hot ones at once
		if flow.Config.RunOnReserve && flow.Status != FlowStatusInactive && !slices.Contains(held, flow.ID) {
			e.loading = append(e.loading, flow)
		}
	}
	defer func() { e.loading = nil }()
	for i, flow := range flows {
		if flow.ID == SharedFlowID { // before the flows that use them
			flow.Status = FlowStatusActive
			e.flows[SharedFlowID] = flow
			e.startSharedLocked()
			flows = slices.Delete(flows, i, i+1)
			break
		}
	}
	deployed := 0
	for _, flow := range flows {
		if err := ValidateFlowID(flow.ID); err != nil {
			slog.Warn("skipping persisted flow with invalid ID", "flow", flow.ID, "err", err)
			continue
		}
		failed := flow.Status == FlowStatusError
		shouldRun := flow.Status == FlowStatusActive || failed
		flow.Status = FlowStatusInactive
		e.flows[flow.ID] = flow

		if !shouldRun || slices.Contains(held, flow.ID) {
			continue
		}
		start := e.startLocked
		if failed {
			start = func(def *Flow) error { return e.deployLocked(def, deployCause{kind: KindStart}) }
		}
		if err := start(flow); err != nil {
			slog.Error("failed to deploy persisted flow", "flow", flow.ID, "err", err)
			flow.Status = FlowStatusError
			e.persistLocked(flow)
			e.publishFlowStatus(flow, err.Error())
			continue
		}
		deployed++
	}

	slog.Info("flows loaded", "known", len(flows), "deployed", deployed)
	return nil
}
