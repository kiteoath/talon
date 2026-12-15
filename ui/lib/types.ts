// JSON shapes returned by cmd/talon-ui/app.go (see internal/ui).
// Kept in one place so pages do not drift from the Go structs.

export interface Overview {
	state: string
	stateLabel: string
	statusDetail: string
	hubUrl: string
	nodeName: string
	nodeId: string
	version: string
	lastSeen: string
	lastSeenLabel: string
	lastSeenUnix: number
	hubReachable: boolean
	hubReachableKnown: boolean
	hubVersion: string
	hubProtocol: number
	tokenConfigured: boolean
	dataDir: string
	configPath: string
}

export interface Connection {
	hub: string
	token: string
	name: string
	hasToken: boolean
	dedicated: boolean
	hostname: string
	configPath: string
	tags: string[]
	hubProxy: string
	tlsMode: 'strict' | 'insecure' | 'pin' | string
	tlsPin: string
	autoReconnect: boolean
}

export interface ConnectionOptionsResult {
	ok: boolean
	message: string
	configPath: string
	hubProxy: string
	tlsMode: string
	tlsPin: string
	autoReconnect: boolean
}

export interface SaveResult {
	ok: boolean
	message: string
	configPath: string
}

export interface TestResult {
	ok: boolean
	message: string
	latencyMs: number
}

export interface PairResult {
	ok: boolean
	message: string
	nodeId?: string
	tokenTip?: string
}

export interface Capability {
	name: string
	description: string
	label: string
	platform: string
	enabled: boolean
	locked: boolean
	disabledBy?: '' | 'local' | 'hub' | 'both'
}

export interface CapabilityPolicy {
	ok: boolean
	disabledCaps: string[]
	shellAllowlist: string[]
	shellDenylist: string[]
	fsAllowPaths: string[]
	execTimeoutSeconds: number
	allowElevated: boolean
	configPath: string
	message: string
}

export interface AuditEntry {
	time: string
	source: string
	action: string
	duration_ms: number
	result: string
}

export interface StartupInfo {
	ok: boolean
	supported: boolean
	autostartEnabled: boolean
	autostartMatches: boolean
	autostartCommand: string
	expectedCommand: string
	mechanism?: string
	mechanismLabel?: string
	detected?: string
	startMinimized: boolean
	crashRestart: boolean
	crashRestartSupported: boolean
	crashRestartDetail: string
	idlePauseMinutes: number
	startupDelaySeconds: number
	registryPath: string
	nodeExe: string
	message: string
	settingsFile: string
	autostartValueName: string
}

export interface VersionInfo {
	current: string
	protocol: number
	os: string
	arch: string
	exePath: string
	dataDir: string
	goVersion: string
	license: string
	configPath: string
	logDir: string
}

export interface ServiceStatus {
	state: 'running' | 'stopped' | 'unknown' | string
	pid: number
	since: string
	detail: string
}

export interface ExportResult {
	ok: boolean
	path: string
	message: string
}

export interface LogInfo {
	file: string
	path: string
	dir: string
	size: number
	lines: string[]
	truncated: boolean
	message: string
}

export interface HubConfig {
	port: number
	baseUrl: string
	token: string
	tokenMask: string
	tokenConfigured: boolean
	failThreshold: number
	failWindow: string
	lockout: string
	trustedProxies: string[]
	publicUrl: string
	configPath: string
	running: boolean
	stateLabel: string
	message: string
	source: string
	last_saved_at: string
}

export interface ActionResult {
	ok: boolean
	message: string
}

export interface UpdateInfo {
	current: string
	latest: string
	available: boolean
	publishedAt: string
	notes: string
	downloadUrl: string
	source: string
	channel: string
	message: string
	checkedAt: string
}

export interface UpdateChannelOption {
	name: string
	label: string
	current: boolean
}

export interface UpdateOptionsInfo {
	ok: boolean
	autoCheckUpdate: boolean
	channel: string
	configured: string
	valid: boolean
	channels: UpdateChannelOption[]
	configPath: string
	message: string
}

export interface UninstallInfo {
	available: boolean
	scriptPath: string
	mode: string
	detail: string
}

export interface UpdateResult {
	ok: boolean
	message: string
	previous: string
	updated: string
	nodeRestarted: boolean
}

export type PageKey = 'overview' | 'connection' | 'capabilities' | 'startup' | 'logs' | 'about' | 'plugins'
