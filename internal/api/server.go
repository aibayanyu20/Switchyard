// Package api implements the Switchyard HTTP API (docs/API.md) and serves
// the embedded web UI.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"switchyard/internal/connlog"
	"switchyard/internal/guard"
	"switchyard/internal/model"
	"switchyard/internal/relay"
	"switchyard/internal/rulelists"
	"switchyard/internal/runtime"
	"switchyard/internal/store"
	"switchyard/internal/upgrade"
)

const (
	maxBodyBytes   = 1 << 20        // ordinary JSON bodies
	maxImportBytes = 1<<20 + 64<<10 // import/parse: 1 MB of text plus JSON overhead
	maxImportText  = 1 << 20        // limit on the "text" field itself
	sessionTTL     = 30 * 24 * time.Hour
	sessionCookie  = "sy_session"
	latencyWorkers = 8
	latencyTimeout = 5 * time.Second
)

// Options configures a Server.
type Options struct {
	Store       *store.Store
	Runtime     *runtime.Manager
	ClashAPI    string // must match the runtime's Options.ClashAPI
	ClashSecret string // must match the runtime's Options.Secret
	Logger      *slog.Logger
	// SingBox is the sing-box binary used to check candidate configs before
	// a mutation is saved ("" = look up "sing-box" in PATH). Should match
	// the runtime's Options.Binary.
	SingBox string
	// Version is the build version reported by GET /api/status ("dev" if empty).
	Version string
	// DataDir (v0.7) holds relay-secret.key and relay-bin/ ("" = in-memory
	// credential key and a temporary binary cache; tests).
	DataDir string
	// SubPort (v0.10) is the port of the subscription listener (-sub-listen),
	// used to build subscription URLs when Settings.SubscriptionBaseURL is
	// empty (0 = 8881).
	SubPort int
	// RequestRestart (备份与迁移) makes the process shut down normally and
	// exit with RestartExitCode so its supervisor starts it again, which
	// applies a staged restore. nil = the user restarts by hand.
	RequestRestart func()
}

// Server holds the API state. Create it with New and mount Handler().
type Server struct {
	st     *store.Store
	rt     *runtime.Manager
	clash  string
	secret string
	log    *slog.Logger
	sbBin  string // sing-box for candidate checks ("" = none)
	ver    string

	// act holds device online state fed by RunActivityPoller.
	act *activityTracker
	// activityEvery is the poll interval (activityInterval; tests shorten it).
	activityEvery time.Duration
	// v0.16 live device speed: while a GET /api/devices/activity?fast=1
	// lease is live (actFastUntil, unix nanos of s.now()) the poller polls
	// every activityFastEvery instead of activityEvery; actKick (cap 1)
	// wakes it when a lease starts. Tests shorten both durations.
	activityFastEvery time.Duration
	activityFastLease time.Duration
	actFastUntil      atomic.Int64
	actKick           chan struct{}

	// host abstracts the host for gateway (旁路由) preflight / detection;
	// gw is the in-memory gateway runtime state (v0.5).
	host *hostEnv
	gw   gatewayRuntime
	// guard is the 断网保护 nftables guard (tests replace it), ks its state.
	guard *guard.Guard
	ks    killSwitchRuntime

	// Relays (中转机, v0.7): in-memory jobs, the SSH dialer (tests replace
	// it), the credential sealer and the sing-box tarball cache.
	jobs        *relay.JobStore
	dialer      relay.Dialer
	sealer      *relay.Sealer
	bin         *relay.Cache
	relayHealth time.Duration // health-check interval (tests shorten it)

	// serverTunnel opens a TCP tunnel through a server's saved SSH login
	// for 下载订阅经由 (default sshServerTunnel; tests replace it).
	serverTunnel func(ctx context.Context, rl model.Relay) (dialFunc, io.Closer, error)

	// mu serialises every mutation together with the apply that follows it.
	mu sync.Mutex

	sessMu   sync.Mutex
	sessions map[string]session // token -> session

	thrMu    sync.Mutex
	failures map[string][]time.Time // client IP -> recent failed logins
	inflight map[string]int         // client IP -> password checks in progress

	now func() time.Time

	// v0.10 subscriptions / usage / external subscriptions
	dataDir     string
	lists       *rulelists.Store // bundled lists of the built-in categories (nil = could not be written)
	subPort     int
	subLim      subLimiter
	tp          trustedProxyCache // Settings.TrustedProxies (v0.10.2)
	simSets     sync.Map          // 模拟请求: rule-set file name → *simSet
	simFetchMu  sync.Mutex
	simFetching map[string]*simFetch // 模拟请求: in-flight rule-set downloads
	sets        *ruleSetFiles        // copies of the remote rule sets
	usageMu     sync.Mutex           // one usage pull round at a time
	extMu       sync.Mutex           // one external refresh at a time
	usageEvery  time.Duration

	// Servers that wait for subscriber changes (serverpush.go; guarded by
	// mu, nil = not read yet), the RunServerPush interval and the pause
	// after a first failure (tests shorten it).
	push      map[int64]*serverPush
	pushEvery time.Duration
	pushRetry time.Duration

	// RunPortRecheck (portrecheck.go): its state, interval and the TCP
	// dialer of its probes (nil = net.DialTimeout; tests replace both).
	recheck      *portRecheck
	recheckEvery time.Duration
	portDial     func(addr string, timeout time.Duration) error

	// 检查版本 / 一键升级: release API, its client, the files that tell how
	// this install upgrades (tests point them elsewhere), the cached check
	// and the RunUpgradeCheck interval.
	upAPI   string
	upHTTP  *http.Client
	upPaths upgrade.Paths
	upMu    sync.Mutex
	upCache versionCache
	upEvery time.Duration

	// 备份与迁移: one staging at a time; restart asks main to exit so the
	// supervisor starts us again; supervised says whether one will (tests
	// replace it).
	backupMu   sync.Mutex
	restart    func()
	supervised func() bool

	// fo is the 备用节点 failover controller state (v0.16, RunFailover).
	fo *failoverState

	// v0.16 实时推送 / 流量统计: the WebSocket hub, the gateway / per-node /
	// host traffic accounting, the config cache the 2 s poll reads devices
	// and the node -> relay map from (cfgGen bumps invalidate it), the last
	// pushed alerts / failover hashes and the host sampler cadence.
	live         *liveHub
	traffic      *trafficAcc
	cfgGen       atomic.Uint64
	cfgCache     cfgCache
	alertsHash   atomic.Uint64
	failoverHash atomic.Uint64
	// alertsPubMu makes "read the open alerts, compare, publish" one step,
	// so a caller holding an older list never publishes after a newer one.
	alertsPubMu sync.Mutex
	// quotaMu serializes evaluateQuotas: a run that read the quotas before
	// a PUT must not raise an alert after the PUT's run cleared it.
	quotaMu sync.Mutex
	// test hooks (nil in production): called right after the alerts list /
	// the quota settings were read.
	hookAlertsRead func()
	hookQuotaRead  func()
	trafficFlush   time.Duration
	hostFast       time.Duration
	hostSlow       time.Duration
	hostKick       chan struct{}

	reqs *requestCollector // 待处理请求 (v0.25)

	// v0.32 连接 page (connections.go): its state, the 1 s poll lease
	// (GET /api/connections) and the page lease (any of its GETs; records
	// 已结束 / 请求日志 and keeps the /logs reader running), both unix nanos
	// of s.now(); the background-recording switch and the name cache.
	// Tests shorten the durations.
	conns         *connTracker
	connFastEvery time.Duration
	connLease     time.Duration
	connWantEvery time.Duration
	connFastUntil atomic.Int64
	connPageUntil atomic.Int64
	connLog       connLogSwitch
	connNameCache connNamesCache
	// 长期保存 (connhistory.go): the day files of 已结束 / 请求日志 (nil =
	// no data dir), the connlog_paused alert, its sync wake-up and timing
	// (tests shorten them).
	hist           *connlog.Log
	histAlert      histAlert
	histKick       chan struct{}
	histAlertAfter time.Duration
	histAlertEvery time.Duration

	stat *statusMon // 服务器实时状态 (serverstatus.go, agentreport.go; tests shorten its durations)
	ping *pingMon   // v0.31 家到服务器的延迟 (serverping.go)
	// reportWait overrides how long a deploy waits for the first report of
	// the server's sy-agent (0 = relay.ReportWait, 15 s; tests shorten it).
	reportWait time.Duration
}

// New creates a Server.
func New(opts Options) *Server {
	lg := opts.Logger
	if lg == nil {
		lg = slog.Default()
	}
	ver := opts.Version
	if ver == "" {
		ver = "dev"
	}
	sealer, err := relay.NewSealer(opts.DataDir)
	if err != nil {
		lg.Error("relay credential key unusable; saved SSH credentials will not survive a restart", "err", err)
		sealer, _ = relay.NewSealer("")
	}
	binDir := ""
	if opts.DataDir != "" {
		binDir = filepath.Join(opts.DataDir, "relay-bin")
	} else if d, err := os.MkdirTemp("", "switchyard-relay-bin-*"); err == nil {
		binDir = d
	}
	srv := &Server{
		jobs:          relay.NewJobStore(),
		dialer:        relay.NewSSHDialer(),
		sealer:        sealer,
		bin:           &relay.Cache{Dir: binDir},
		relayHealth:   relayHealthInterval,
		ver:           ver,
		act:           newActivityTracker(),
		activityEvery: activityInterval,
		host:          realHost(),
		guard:         guard.New(),
		st:            opts.Store,
		rt:            opts.Runtime,
		clash:         opts.ClashAPI,
		secret:        opts.ClashSecret,
		log:           lg,
		sbBin:         resolveSingBox(opts.SingBox),
		sessions:      map[string]session{},
		failures:      map[string][]time.Time{},
		inflight:      map[string]int{},
		now:           time.Now,
		dataDir:       opts.DataDir,
		subPort:       opts.SubPort,
		usageEvery:    usagePullInterval,
		pushEvery:     pushTickInterval,
		pushRetry:     pushRetryFirst,
		recheck:       newPortRecheck(),
		recheckEvery:  portRecheckEvery,
		upAPI:         upgrade.DefaultAPIURL,
		upHTTP:        &http.Client{Timeout: versionCheckTimeout},
		upPaths:       upgrade.DefaultPaths,
		upCache:       versionCache{checkMu: make(sync1, 1)},
		upEvery:       upgradeTickInterval,
		fo:            newFailoverState(),
		reqs:          newRequestCollector(),
		conns:         newConnTracker(),
		connFastEvery: connFastInterval,
		connLease:     connLeaseTime,
		connWantEvery: connWantCheck,
		stat:          newStatusMon(),
		ping:          newPingMon(),
		sets:          newRuleSetFiles(),
	}
	if ls, err := rulelists.Open(srv.ruleListPath()); err != nil {
		lg.Error("rule lists", "err", err)
	} else {
		srv.lists = ls
	}
	srv.jobs.OnDone = srv.jobDone
	srv.ping.fwd = srv.stat.forwarder // 经中转测延迟 without 状态上报 borrows the SSH fallback sessions
	srv.ping.agent = srv.stat.agentReady
	// the 服务器 page is watched while the live topic "servers" is subscribed
	srv.stat.subscribed = func() bool { return srv.live.subscribed(topicServers) }
	srv.activityFastEvery = activityFastInterval
	srv.activityFastLease = activityFastLeaseTime
	srv.actKick = make(chan struct{}, 1)
	srv.serverTunnel = srv.sshServerTunnel
	srv.restart = opts.RequestRestart
	srv.supervised = srv.supervisedDefault
	srv.traffic = newTrafficAcc(opts.Store, func() time.Time { return srv.now() })
	srv.trafficFlush = trafficFlushEvery
	srv.hostFast, srv.hostSlow = hostSampleFast, hostSampleSlow
	srv.hostKick = make(chan struct{}, 1)
	srv.live = newLiveHub()
	srv.live.snapshot = srv.liveSnapshot
	srv.live.onFast = func() {
		select {
		case srv.actKick <- struct{}{}:
		default:
		}
	}
	srv.histKick = make(chan struct{}, 1)
	srv.histAlertAfter, srv.histAlertEvery = histAlertAfter, histAlertEvery
	if opts.DataDir != "" {
		srv.hist = srv.newConnHistory(filepath.Join(opts.DataDir, "logs", "connections"))
		srv.conns.sink = histSink{srv}
	}
	srv.live.onFirstSub = func(topic int) {
		switch topic {
		case topicHost:
			select {
			case srv.hostKick <- struct{}{}:
			default:
			}
		case topicServers:
			srv.stat.wake() // the SSH fallback sessions start at once
		}
	}
	return srv
}

// Handler returns the root handler (API + static UI).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	pub := func(pattern string, h http.HandlerFunc) { mux.HandleFunc(pattern, h) }
	priv := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, s.requireAuth(h)) }

	pub("GET /api/auth/state", s.handleAuthState)
	pub("POST /api/auth/setup/check", s.handleSetupCheck)
	pub("POST /api/auth/setup", s.handleSetup)
	pub("POST /api/auth/setup/inspect", s.handleSetupBackupInspect)
	pub("POST /api/auth/setup/restore", s.handleSetupBackupRestore)
	pub("GET /api/auth/setup/last-restore", s.handleSetupLastRestore)
	pub("POST /api/auth/login", s.handleLogin)
	pub("POST /api/auth/logout", s.handleLogout)
	priv("POST /api/auth/account", s.handleAccount)
	priv("POST /api/auth/password", s.handleChangePassword)

	priv("GET /api/status", s.handleStatus)
	priv("GET /api/system/addresses", s.handleAddresses)
	priv("GET /api/system/version", s.handleSystemVersion)
	priv("POST /api/system/version/check", s.handleCheckVersion)
	priv("GET /api/system/upgrade", s.handleUpgradeStatus)
	priv("POST /api/system/upgrade", s.handleStartUpgrade)
	priv("PUT /api/system/upgrade/settings", s.handlePutUpgradeSettings)
	priv("POST /api/system/backup/export", s.handleBackupExport)
	priv("POST /api/system/backup/inspect", s.handleBackupInspect)
	priv("POST /api/system/backup/restore", s.handleBackupRestore)
	priv("GET /api/system/backup/last", s.handleBackupLast)
	priv("DELETE /api/system/backup/pending", s.handleCancelPendingRestore)

	priv("GET /api/nodes", s.handleListNodes)
	priv("POST /api/nodes/parse", s.handleParseNodes)
	priv("POST /api/nodes/import", s.handleImportNodes)
	priv("POST /api/nodes/latency", s.handleLatency)
	priv("POST /api/nodes", s.handleCreateNode)
	priv("PUT /api/nodes/{id}", s.handleUpdateNode)
	priv("DELETE /api/nodes/{id}", s.handleDeleteNode)
	priv("POST /api/nodes/batch", s.handleNodesBatch)
	priv("PUT /api/nodes/{id}/rules", s.handleSetNodeRules)

	priv("GET /api/rules/global", s.handleGetGlobalRules)
	priv("PUT /api/rules/global", s.handleSetGlobalRules)
	priv("GET /api/rules/global/check", s.handleGlobalRuleCheck)

	priv("GET /api/devices", s.handleListDevices)
	priv("POST /api/devices", s.handleCreateDevice)
	priv("GET /api/devices/activity", s.handleActivity)
	priv("POST /api/devices/batch", s.handleDevicesBatch)
	priv("GET /api/devices/{id}", s.handleGetDevice)
	priv("PUT /api/devices/{id}", s.handleUpdateDevice)
	priv("DELETE /api/devices/{id}", s.handleDeleteDevice)
	priv("PUT /api/devices/{id}/rules", s.handleReplaceRules)
	priv("POST /api/devices/{id}/password", s.handleRegenPassword)
	priv("POST /api/devices/{id}/explain", s.handleExplain)
	priv("POST /api/devices/{id}/check", s.handleCheckDevice)
	priv("GET /api/devices/{id}/effective-rules", s.handleEffectiveRules)
	priv("GET /api/devices/{id}/rule-check", s.handleDeviceRuleCheck)
	// v0.32 设备专用的规则方案
	priv("POST /api/devices/{id}/rule-profile/copy", s.handleCopyDeviceProfile)
	priv("POST /api/devices/{id}/rule-profile/recopy", s.handleRecopyDeviceProfile)
	priv("POST /api/devices/{id}/rule-profile/revert", s.handleRevertDeviceProfile)
	priv("GET /api/topology", s.handleTopology)
	priv("GET /api/config-graph", s.handleConfigGraph)             // v0.19 规则走向
	priv("GET /api/config-check", s.handleConfigCheck)             // v0.19 风险检查
	priv("POST /api/config-check/apply", s.handleConfigCheckApply) // v0.19 一键开启
	priv("GET /api/failover", s.handleFailoverStatus)
	priv("POST /api/simulate", s.handleSimulate)
	priv("GET /api/rule-library", s.handleRuleLibrary)
	priv("GET /api/rule-library/{name}", s.handleRuleLibraryEntries)
	priv("POST /api/rule-library/convert", s.handleRuleLibraryConvert)
	priv("POST /api/rule-sets/import/preview", s.handleImportPreview)

	priv("GET /api/requests", s.handleListRequests) // v0.25 待处理请求
	priv("DELETE /api/requests", s.handleClearRequests)
	priv("PUT /api/requests/settings", s.handlePutRequestSettings)
	priv("GET /api/requests/log", s.handleRequestLog) // v0.32 连接 page: 请求日志
	priv("DELETE /api/requests/log", s.handleClearRequestLog)
	priv("GET /api/connections", s.handleConnections) // v0.32 连接 page
	priv("GET /api/connections/closed", s.handleClosedConnections)
	priv("DELETE /api/connections/closed", s.handleClearClosed)
	priv("POST /api/connections/close", s.handleCloseConnections)
	priv("GET /api/connections/settings", s.handleGetConnSettings)
	priv("PUT /api/connections/settings", s.handlePutConnSettings)
	priv("GET /api/connections/history", s.handleConnHistory) // v0.32 长期保存
	priv("DELETE /api/connections/history", s.handleClearConnHistory)
	priv("DELETE /api/connections/{id}", s.handleCloseConnection)
	priv("POST /api/requests/ignore", s.handleIgnoreRequests)
	priv("DELETE /api/requests/ignore/{site}", s.handleUnignoreRequest)
	priv("POST /api/requests/inspect", s.handleInspectRequest)
	priv("POST /api/requests/rules", s.handleRequestRules)

	priv("GET /api/gateway/settings", s.handleGetGatewaySettings)
	priv("PUT /api/gateway/settings", s.handlePutGatewaySettings)
	priv("GET /api/gateway/preflight", s.handleGatewayPreflight)
	priv("GET /api/gateway/clients", s.handleGatewayClients)
	priv("DELETE /api/gateway/clients/{ip}", s.handleDismissGatewayClient)

	priv("GET /api/relays", s.handleListRelays)
	priv("POST /api/relays/probe", s.handleProbeRelay)
	priv("POST /api/relays", s.handleCreateRelay)
	priv("GET /api/relays/binaries", s.handleRelayBinaries)
	priv("GET /api/relays/jobs/{jobId}", s.handleGetRelayJob)
	priv("POST /api/relays/jobs/{jobId}/cancel", s.handleCancelRelayJob)
	priv("GET /api/relays/{id}", s.handleGetRelay)
	priv("PUT /api/relays/{id}", s.handleUpdateRelay)
	priv("DELETE /api/relays/{id}", s.handleDeleteRelay)
	// POST /api/relays/{id}/deploy|uninstall|test|suggest and
	// POST /api/relays/binaries/{arch} share one pattern (ServeMux would
	// reject them as conflicting).
	priv("POST /api/relays/{id}/{action}", s.handleRelayAction)

	// v0.9 我的服务器: canonical prefix /api/servers (same handlers; the
	// /api/relays routes above stay as aliases with superset responses).
	priv("GET /api/servers", s.handleListServers)
	priv("GET /api/servers/catalog", s.handleServerCatalog)
	priv("GET /api/servers/status", s.handleServerStatus)
	priv("POST /api/servers/ping", s.handleServerPingNow)
	priv("GET /api/servers/ping/settings", s.handleServerPingSettings)
	priv("PUT /api/servers/ping/settings", s.handleSetServerPingSettings)
	priv("POST /api/servers/probe", s.handleProbeRelay)
	priv("POST /api/servers", s.handleCreateRelay)
	priv("GET /api/servers/binaries", s.handleRelayBinaries)
	priv("GET /api/servers/jobs/{jobId}", s.handleGetRelayJob)
	priv("POST /api/servers/jobs/{jobId}/cancel", s.handleCancelRelayJob)
	priv("GET /api/servers/{id}", s.handleGetServer)
	priv("PUT /api/servers/{id}", s.handleUpdateRelay)
	priv("PUT /api/servers/{id}/info", s.handleServerInfo)
	priv("DELETE /api/servers/{id}", s.handleDeleteRelay)
	priv("POST /api/servers/{id}/{action}", s.handleRelayAction)
	priv("GET /api/nodes/{id}/share", s.handleNodeShare)

	// v0.10 subscriptions, rule profiles, external subscriptions, usage
	priv("GET /api/subscribers", s.handleListSubscribers)
	priv("POST /api/subscribers", s.handleCreateSubscriber)
	priv("GET /api/subscribers/{id}", s.handleGetSubscriber)
	priv("PUT /api/subscribers/{id}", s.handleUpdateSubscriber)
	priv("DELETE /api/subscribers/{id}", s.handleDeleteSubscriber)
	priv("GET /api/subscribers/{id}/preview", s.handlePreviewSubscriber)
	priv("POST /api/subscribers/{id}/{action}", s.handleSubscriberAction)
	priv("GET /api/rule-profiles", s.handleListRuleProfiles)
	priv("POST /api/rule-profiles", s.handleSaveRuleProfile)
	priv("PUT /api/rule-profiles/{id}", s.handleSaveRuleProfile)
	priv("DELETE /api/rule-profiles/{id}", s.handleDeleteRuleProfile)
	priv("GET /api/rule-profiles/{id}/check", s.handleProfileRuleCheck)
	priv("GET /api/rule-profiles/{id}/picks", s.handleProfilePicks)
	priv("GET /api/server-extras", s.handleGetServerExtras)
	priv("PUT /api/server-extras/{id}", s.handlePutServerExtras)
	priv("POST /api/servers/{id}/adopt", s.handleAdoptServer)
	priv("POST /api/servers/legacy", s.handleDetectLegacy)
	priv("GET /api/external-subs", s.handleListExternalSubs)
	priv("POST /api/external-subs", s.handleCreateExternalSub)
	priv("PUT /api/external-subs/order", s.handleOrderExternalSubs)
	priv("GET /api/external-subs/{id}", s.handleGetExternalSub)
	priv("PUT /api/external-subs/{id}", s.handleUpdateExternalSub)
	priv("DELETE /api/external-subs/{id}", s.handleDeleteExternalSub)
	priv("POST /api/external-subs/{id}/refresh", s.handleRefreshExternalSub)
	priv("GET /api/external-subs/{id}/rules", s.handleExternalSubRules)
	priv("PUT /api/external-subs/{id}/groups", s.handleExternalSubGroups)
	priv("GET /api/usage/summary", s.handleUsageSummary)
	priv("GET /api/usage/subscribers", s.handleUsageSubscribers)
	priv("GET /api/usage/subscribers/{id}", s.handleUsageSubscriber)
	priv("GET /api/usage/servers", s.handleUsageServers)
	priv("GET /api/usage/fetch-log", s.handleFetchLog)
	priv("POST /api/usage/refresh", s.handleUsageRefresh)
	priv("GET /api/usage/export.csv", s.handleUsageExport)
	priv("GET /api/live", s.handleLive)
	priv("GET /api/traffic/live", s.handleTrafficLive)
	priv("GET /api/traffic/gateway", s.handleTrafficGateway)
	priv("GET /api/traffic/nodes", s.handleTrafficNodes)
	priv("GET /api/traffic/nodes/series", s.handleTrafficNodeSeries)
	priv("GET /api/traffic/host", s.handleTrafficHost)
	priv("GET /api/traffic/host/settings", s.handleGetHostTrafficSettings)
	priv("PUT /api/traffic/host/settings", s.handlePutHostTrafficSettings)
	priv("GET /api/alerts", s.handleListAlerts)
	priv("POST /api/alerts/{id}/resolve", s.handleResolveAlert)

	priv("GET /api/settings", s.handleGetSettings)
	priv("PUT /api/settings", s.handlePutSettings)
	priv("GET /api/config/current", s.handleConfigCurrent)
	priv("GET /api/config/versions", s.handleListVersions)
	priv("GET /api/config/versions/{id}", s.handleGetVersion)
	priv("POST /api/apply", s.handleApply)

	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "接口不存在")
	})
	mux.Handle("/", staticHandler())
	return s.logRequests(csrfGuard(mux))
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

type errorBody struct {
	Error    string   `json:"error"`
	Code     string   `json:"code,omitempty"`
	Problems []string `json:"problems,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, errorBody{Error: msg})
}

// writeErrorCode writes {error: msg, code: code}.
func writeErrorCode(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, errorBody{Error: msg, Code: code})
}

func writeProblems(w http.ResponseWriter, msg string, problems []string) {
	if problems == nil {
		problems = []string{msg}
	}
	writeJSON(w, http.StatusBadRequest, errorBody{Error: msg, Problems: problems})
}

// writeStoreErr maps store errors to HTTP statuses.
func (s *Server) writeStoreErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "未找到："+trimSentinel(err, store.ErrNotFound))
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, trimSentinel(err, store.ErrConflict))
	default:
		s.log.Error("store error", "err", err)
		writeError(w, http.StatusInternalServerError, "内部错误："+err.Error())
	}
}

func trimSentinel(err, sentinel error) string {
	msg := err.Error()
	if m, ok := strings.CutPrefix(msg, sentinel.Error()+": "); ok {
		return m
	}
	return msg
}

// decodeJSON decodes the request body into v with a size limit. It writes a
// 400 and returns false on failure.
func decodeJSON(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil {
		var mbe *http.MaxBytesError
		var re *requestError
		switch {
		case errors.As(err, &re):
			writeError(w, http.StatusBadRequest, re.msg)
		case errors.As(err, &mbe):
			writeError(w, http.StatusRequestEntityTooLarge, "请求体过大")
		case errors.Is(err, io.EOF):
			writeError(w, http.StatusBadRequest, "请求体为空")
		default:
			writeError(w, http.StatusBadRequest, "JSON 格式错误："+err.Error())
		}
		return false
	}
	if dec.More() {
		writeError(w, http.StatusBadRequest, "JSON 格式错误：多余的内容")
		return false
	}
	return true
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "无效的 id")
		return 0, false
	}
	return id, true
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		if !strings.HasPrefix(r.URL.Path, "/api/") || (r.URL.Path == "/api/live" && rec.status == http.StatusSwitchingProtocols) {
			return // live sockets log their own open / close at Debug
		}
		level := slog.LevelDebug
		if rec.status >= 500 {
			level = slog.LevelError
		} else if r.Method != http.MethodGet {
			level = slog.LevelInfo
		}
		s.log.Log(r.Context(), level, "http", "method", r.Method, "path", r.URL.Path,
			"status", rec.status, "dur", time.Since(start).Round(time.Millisecond))
	})
}

// ctxNoCancel is used for work that must finish even if the client goes away.
func ctxNoCancel(r *http.Request) context.Context { return context.WithoutCancel(r.Context()) }
