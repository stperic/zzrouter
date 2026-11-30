package instance

import (
	"maps"
	"slices"

	"github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/constants"
	"github.com/stperic/zzrouter/pkg/httperr"
)

// Status represents the lifecycle state of a provider instance.
type Status string

const (
	StatusStarting   Status = "starting"
	StatusRunning    Status = "running"
	StatusUnhealthy  Status = "unhealthy"
	StatusStopping   Status = "stopping"
	StatusStopped    Status = "stopped"
	StatusFailed     Status = "failed"
	StatusRestarting Status = "restarting"
)

// StartedBy says what started a run: a management call, an inference request, or another client of its daemon.
type StartedBy string

const (
	StartedByAPI      StartedBy = "api"
	StartedByRequest  StartedBy = "request"
	StartedByExternal StartedBy = "external"
)

// IsTerminal returns true if the status represents a final state (stopped or failed).
// Terminal instances should not block lifecycle operations like upgrade or uninstall.
func (s Status) IsTerminal() bool {
	return s == StatusStopped || s == StatusFailed
}

// ListableStatuses includes stopped pins retained without a run.
func ListableStatuses() []Status {
	return []Status{StatusStarting, StatusRunning, StatusUnhealthy, StatusStopping, StatusFailed, StatusRestarting, StatusStopped}
}

// LaunchMode represents how a provider process is launched.
type LaunchMode string

const (
	LaunchModeNative LaunchMode = "native"
)

// LaunchCommand is the structured command used to launch a process.
type LaunchCommand struct {
	Command     string            `json:"command"`
	Args        []string          `json:"args"`
	Environment map[string]string `json:"environment,omitempty"`
	WorkingDir  string            `json:"working_dir,omitempty"`
}

// Config contains configuration for launching an instance.
type Config struct {
	Endpoint         string            `json:"endpoint,omitempty"`
	Runtime          string            `json:"runtime,omitempty"`
	DisposablePlanID string            `json:"disposable_plan_id,omitempty"`
	Provider         string            `json:"provider"`
	LaunchMode       LaunchMode        `json:"launch_mode"`
	Model            string            `json:"model,omitempty"`
	Port             int               `json:"port,omitempty"`
	EnvVars          map[string]string `json:"env_vars,omitempty"`
	Parameters       map[string]string `json:"parameters,omitempty"`
}

// InstanceInfo is a read-only snapshot of an instance for API responses.
// Public APIs return this instead of a mutable *Instance pointer.
type InstanceInfo struct {
	TargetRevision    string           `json:"target_revision,omitempty"`
	Listener          *ListenerInfo    `json:"listener,omitempty"`
	Activity          *Activity        `json:"activity,omitempty"`
	Browser           *BrowserInfo     `json:"browser,omitempty"`
	RecordOnly        bool             `json:"record_only,omitempty"`
	Refusal           error            `json:"-"`
	LastRefusal       *httperr.Refusal `json:"last_refusal,omitempty"`
	BaseURL           string           `json:"base_url,omitempty"`
	EngineBusy        bool             `json:"engine_busy,omitempty"`
	MemoryCommitments map[string]int64 `json:"memory_commitments_mib,omitempty"`
	Runtime           string           `json:"runtime,omitempty"`
	DisposablePlanID  string           `json:"disposable_plan_id,omitempty"`
	ID                string           `json:"id"`
	Provider          string           `json:"provider"`
	LaunchMode        string           `json:"launch_mode,omitempty"`
	Model             string           `json:"model,omitempty"`
	// Endpoint is the serving label reported to callers; shared daemon runs keep a separate key.
	Endpoint              string            `json:"endpoint,omitempty"`
	SourceRepo            string            `json:"source_repo,omitempty"`
	SizeBytes             int64             `json:"size_bytes,omitempty"`
	Processor             string            `json:"processor,omitempty"`
	ContextLength         int               `json:"context_length,omitempty"`
	Cache                 *CacheCapacity    `json:"cache,omitempty"`
	ExpiresAt             string            `json:"expires_at,omitempty"` // when the daemon serving the run unloads it idle
	ProcessID             int               `json:"process_id,omitempty"`
	Port                  int               `json:"port"`
	Status                Status            `json:"status"`
	HealthURL             string            `json:"health_url"`
	Node                  string            `json:"node,omitempty"`
	StartedAt             string            `json:"started_at,omitempty"`
	Uptime                string            `json:"uptime,omitempty"`
	KeepAlive             string            `json:"keep_alive,omitempty"`
	Pinned                bool              `json:"pinned,omitempty"`
	LastActivity          string            `json:"last_activity,omitempty"`
	LastHealthCheck       string            `json:"last_health_check,omitempty"`
	ErrorMessage          string            `json:"error_message,omitempty"`
	WaitingOn             string            `json:"waiting_on,omitempty"`   // run a queued launch waits for
	EvictedRuns           []EvictedRun      `json:"evicted_runs,omitempty"` // idle runs this launch stopped for GPU memory
	AdmissionWarning      *AdmissionWarning `json:"admission_warning,omitempty"`
	StartedBy             StartedBy         `json:"started_by,omitempty"`
	Failure               *FailureInfo      `json:"failure,omitempty"`
	ActiveRequests        int64             `json:"active_requests,omitempty"`
	RequestsAdmitted      uint64            `json:"requests_admitted,omitempty"`
	MaxConcurrentRequests int               `json:"max_concurrent_requests,omitempty"`
	Parameters            map[string]string `json:"parameters,omitempty"`
	// ResolvedParameters is what the process actually launched with,
	// as opposed to Parameters, which is only what the caller asked for.
	ResolvedParameters map[string]string `json:"resolved_parameters,omitempty"`
	Environment        map[string]string `json:"environment,omitempty"`
	// ParametersStatus compares what the run was launched with to what its
	// config resolves to now. Absent where nothing launched the run from
	// config (an external daemon's model) or the node predates the field;
	// either way it reads as unknown.
	ParametersStatus *ParametersStatus `json:"parameters_status,omitempty"`
}

// BrowserInfo describes native browser access validated by the owning node.
// URL is added by the coordinator only while its separate-origin gateway is serving.
type BrowserInfo struct {
	Name string `json:"name"`
	URL  string `json:"url,omitempty"`
}

// ListenerInfo records the node-local listener selected by launch configuration.
// Reachability from another machine is never implied by a configured bind address.
type ListenerInfo struct {
	BindHosts      []string `json:"bind_hosts,omitempty"` // Full configured list when the engine binds multiple addresses.
	URL            string   `json:"url,omitempty"`
	Host           string   `json:"host,omitempty"`
	Scope          string   `json:"scope"`
	Authentication string   `json:"authentication"`
	Source         string   `json:"source"`
}

func (l *ListenerInfo) clone() *ListenerInfo {
	if l == nil {
		return nil
	}
	copy := *l
	copy.BindHosts = slices.Clone(l.BindHosts)
	return &copy
}

// CacheCapacity holds engine reports only; tokens are per pool, never an inferred aggregate.
type CacheCapacity struct {
	KVTokens       int64   `json:"kv_tokens,omitempty"`
	KVPools        int64   `json:"kv_pools,omitempty"`
	SequenceSlots  int64   `json:"sequence_slots,omitempty"`
	ContextTokens  int64   `json:"context_tokens,omitempty"`
	Sharing        string  `json:"sharing,omitempty"`
	MaxConcurrency float64 `json:"max_concurrency,omitempty"`
}

// EvictedRun is an idle run a launch stopped to fit its GPU memory budget.
type EvictedRun struct {
	Provider string `json:"provider,omitempty"`
	RunID    string `json:"run_id"`
	Model    string `json:"model,omitempty"`
	// FreedMiB is the GPU memory the driver attributed to the run when it was stopped.
	FreedMiB int64 `json:"freed_mib"`
}

// AdmissionEffects separates serving transitions from successfully reclaimed memory.
type AdmissionEffects struct {
	EvictedRuns    []EvictedRun
	CatalogChanged bool
	Warning        *AdmissionWarning
}

// AdmissionWarning reports the fit refusal an operator allowed the run to proceed past.
type AdmissionWarning struct {
	Message           string         `json:"message"`
	KeptRun           string         `json:"kept_run,omitempty"`
	CreditedMiB       *int64         `json:"credited_mib,omitempty"`
	BudgetKind        string         `json:"budget_kind,omitempty"`
	Parameter         string         `json:"parameter"`
	Device            string         `json:"device"`
	RequiredMiB       int64          `json:"required_mib"`
	FreeMiB           int64          `json:"free_mib"`
	Holders           []MemoryHolder `json:"holders"`
	AttributionReason string         `json:"attribution_reason,omitempty"`
}

// MemoryHolder describes driver attribution without exposing process command lines.
type MemoryHolder struct {
	PID                  int    `json:"pid,omitempty"`
	MemoryMiB            *int64 `json:"memory_mib,omitempty"`
	Run                  string `json:"run,omitempty"`
	Model                string `json:"model,omitempty"`
	Ownership            string `json:"ownership"`
	Provider             string `json:"provider,omitempty"`
	UnusedCommitmentMiB  int64  `json:"unused_commitment_mib,omitempty"`
	ReclaimSkippedReason string `json:"reclaim_skipped_reason,omitempty"`
}

func (w *AdmissionWarning) clone() *AdmissionWarning {
	if w == nil {
		return nil
	}
	out := *w
	if w.CreditedMiB != nil {
		out.CreditedMiB = new(*w.CreditedMiB)
	}
	out.Holders = slices.Clone(w.Holders)
	for i, holder := range out.Holders {
		if holder.MemoryMiB != nil {
			out.Holders[i].MemoryMiB = new(*holder.MemoryMiB)
		}
	}
	return &out
}

// Resolved is what one launch computed from config: the values its
// process was given, before node-local paths replace asset names.
type Resolved struct {
	Listener    *ListenerInfo
	Browser     *BrowserReceipt
	Features    map[string]string
	FeatureHTTP map[string]config.FeatureHTTP
	WorkingDir  string
	Commitments map[string]int64
	Runtime     string
	// Execution fingerprints the effective runtime and wire contract.
	Execution     string
	WireEndpoints []string
	Parameters    map[string]string
	Environment   map[string]string
	// Files maps each parameter that names a file to the digest of that
	// file's content, so a file replaced under the same name is a change.
	Files map[string]string
}

// BrowserReceipt records the approved source and execution captured by canonical launch preparation.
type BrowserReceipt struct {
	Endpoint          string
	Name              string
	InstallPlanID     string
	SourceSHA256      string
	RecipeFingerprint string
	Contract          string
	Execution         string
}

func (r Resolved) clone() Resolved {
	var browser *BrowserReceipt
	if r.Browser != nil {
		copy := *r.Browser
		browser = &copy
	}
	return Resolved{
		Listener: r.Listener.clone(),
		Browser:  browser,
		Features: maps.Clone(r.Features), FeatureHTTP: maps.Clone(r.FeatureHTTP),
		Runtime: r.Runtime, WorkingDir: r.WorkingDir, Commitments: maps.Clone(r.Commitments),
		Execution: r.Execution, WireEndpoints: slices.Clone(r.WireEndpoints),
		Parameters:  copyStringMap(r.Parameters),
		Environment: copyStringMap(r.Environment),
		Files:       copyStringMap(r.Files),
	}
}

// ParametersState says whether a run still has what its config resolves to.
// The words match process.EnvState: only "stale" means a restart is owed.
type ParametersState string

const (
	ParametersCurrent ParametersState = "current"
	ParametersStale   ParametersState = "stale"
	// ParametersUnknown: the config as it stands would not launch, so
	// there is nothing to compare against, and a restart would leave the
	// model down. Error says why.
	ParametersUnknown ParametersState = "unknown"
)

// ParametersStatus is a run's ParametersState with the keys behind it, as
// "parameters.<key>" and "environment.<KEY>" paths.
type ParametersStatus struct {
	// Provider is the config key the run was judged against, which can
	// differ from the spelling the run was launched under ("llama.cpp").
	Provider string          `json:"provider"`
	State    ParametersState `json:"state"`
	// Changed lists what a restart would launch differently.
	Changed []string `json:"changed,omitempty"`
	// Overridden lists keys the run was launched with explicitly whose
	// config value now differs. A restart replays the run's own value, so
	// a config change to these does not reach it.
	Overridden []string `json:"overridden,omitempty"`
	Error      string   `json:"error,omitempty"`
}

// FailedInstanceTTL is how long to keep failed instances before auto-cleanup.
const FailedInstanceTTL = constants.InstanceFailedTTL

// FileMount represents a file or directory to be made available to an instance.
type FileMount struct {
	Name      string `json:"name" yaml:"name"`                                 // Identifier (e.g., "model", "config")
	NodePath  string `json:"host_path" yaml:"host_path"`                       // Host path to the file or directory
	ReadOnly  bool   `json:"read_only,omitempty" yaml:"read_only,omitempty"`   // Whether mount is read-only
	IsOutput  bool   `json:"is_output,omitempty" yaml:"is_output,omitempty"`   // Whether this is an output file
	ArgFormat string `json:"arg_format,omitempty" yaml:"arg_format,omitempty"` // CLI arg format (e.g., "--model=%s")
	EnvVar    string `json:"env_var,omitempty" yaml:"env_var,omitempty"`       // Environment variable name for the path
}

// NativeConfig contains native process-specific configuration overrides.
type NativeConfig struct {
	Command []string `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
}
