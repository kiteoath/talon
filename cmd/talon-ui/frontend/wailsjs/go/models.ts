export namespace audit {
	
	export class Entry {
	    // Go type: time
	    time: any;
	    source: string;
	    action: string;
	    duration_ms: number;
	    result: string;
	
	    static createFrom(source: any = {}) {
	        return new Entry(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.time = this.convertValues(source["time"], null);
	        this.source = source["source"];
	        this.action = source["action"];
	        this.duration_ms = source["duration_ms"];
	        this.result = source["result"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

export namespace executor {
	
	export class BrowserCheckResult {
	    op: string;
	    runtime: string;
	    installed: boolean;
	    path: string;
	    installedVersion: string;
	    latestVersion: string;
	    updateAvailable: boolean;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new BrowserCheckResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.op = source["op"];
	        this.runtime = source["runtime"];
	        this.installed = source["installed"];
	        this.path = source["path"];
	        this.installedVersion = source["installedVersion"];
	        this.latestVersion = source["latestVersion"];
	        this.updateAvailable = source["updateAvailable"];
	        this.message = source["message"];
	    }
	}

}

export namespace ui {
	
	export class ActionResult {
	    ok: boolean;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new ActionResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ok = source["ok"];
	        this.message = source["message"];
	    }
	}
	export class BrowserCandidate {
	    path: string;
	    label: string;
	
	    static createFrom(source: any = {}) {
	        return new BrowserCandidate(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.path = source["path"];
	        this.label = source["label"];
	    }
	}
	export class BrowserSettings {
	    executable: string;
	    profileDir: string;
	    proxy: string;
	    runtime: string;
	    candidates: BrowserCandidate[];
	    autoPath: string;
	    chromiumInstalled: boolean;
	    chromiumPath: string;
	    chromiumVersion: string;
	    playwrightInstalled: boolean;
	    playwrightPath: string;
	    playwrightVersion: string;
	    playwrightSource: string;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new BrowserSettings(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.executable = source["executable"];
	        this.profileDir = source["profileDir"];
	        this.proxy = source["proxy"];
	        this.runtime = source["runtime"];
	        this.candidates = this.convertValues(source["candidates"], BrowserCandidate);
	        this.autoPath = source["autoPath"];
	        this.chromiumInstalled = source["chromiumInstalled"];
	        this.chromiumPath = source["chromiumPath"];
	        this.chromiumVersion = source["chromiumVersion"];
	        this.playwrightInstalled = source["playwrightInstalled"];
	        this.playwrightPath = source["playwrightPath"];
	        this.playwrightVersion = source["playwrightVersion"];
	        this.playwrightSource = source["playwrightSource"];
	        this.message = source["message"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class BrowserUpdateCheck {
	    chromium: executor.BrowserCheckResult;
	    playwright: executor.BrowserCheckResult;
	    error: string;
	
	    static createFrom(source: any = {}) {
	        return new BrowserUpdateCheck(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.chromium = this.convertValues(source["chromium"], executor.BrowserCheckResult);
	        this.playwright = this.convertValues(source["playwright"], executor.BrowserCheckResult);
	        this.error = source["error"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class Capability {
	    name: string;
	    description: string;
	    label: string;
	    platform: string;
	    enabled: boolean;
	    locked: boolean;
	    disabledBy: string;
	
	    static createFrom(source: any = {}) {
	        return new Capability(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.description = source["description"];
	        this.label = source["label"];
	        this.platform = source["platform"];
	        this.enabled = source["enabled"];
	        this.locked = source["locked"];
	        this.disabledBy = source["disabledBy"];
	    }
	}
	export class CapabilityPolicy {
	    ok: boolean;
	    disabledCaps: string[];
	    shellAllowlist: string[];
	    shellDenylist: string[];
	    fsAllowPaths: string[];
	    execTimeoutSeconds: number;
	    allowElevated: boolean;
	    configPath: string;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new CapabilityPolicy(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ok = source["ok"];
	        this.disabledCaps = source["disabledCaps"];
	        this.shellAllowlist = source["shellAllowlist"];
	        this.shellDenylist = source["shellDenylist"];
	        this.fsAllowPaths = source["fsAllowPaths"];
	        this.execTimeoutSeconds = source["execTimeoutSeconds"];
	        this.allowElevated = source["allowElevated"];
	        this.configPath = source["configPath"];
	        this.message = source["message"];
	    }
	}
	export class Connection {
	    hub: string;
	    token: string;
	    name: string;
	    hasToken: boolean;
	    dedicated: boolean;
	    hostname: string;
	    configPath: string;
	    tags: string[];
	    hubProxy: string;
	    tlsMode: string;
	    tlsPin: string;
	    autoReconnect: boolean;
	
	    static createFrom(source: any = {}) {
	        return new Connection(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.hub = source["hub"];
	        this.token = source["token"];
	        this.name = source["name"];
	        this.hasToken = source["hasToken"];
	        this.dedicated = source["dedicated"];
	        this.hostname = source["hostname"];
	        this.configPath = source["configPath"];
	        this.tags = source["tags"];
	        this.hubProxy = source["hubProxy"];
	        this.tlsMode = source["tlsMode"];
	        this.tlsPin = source["tlsPin"];
	        this.autoReconnect = source["autoReconnect"];
	    }
	}
	export class ConnectionOptionsResult {
	    ok: boolean;
	    message: string;
	    configPath: string;
	    hubProxy: string;
	    tlsMode: string;
	    tlsPin: string;
	    autoReconnect: boolean;
	
	    static createFrom(source: any = {}) {
	        return new ConnectionOptionsResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ok = source["ok"];
	        this.message = source["message"];
	        this.configPath = source["configPath"];
	        this.hubProxy = source["hubProxy"];
	        this.tlsMode = source["tlsMode"];
	        this.tlsPin = source["tlsPin"];
	        this.autoReconnect = source["autoReconnect"];
	    }
	}
	export class CuaStatus {
	    installed: boolean;
	    path: string;
	    version: string;
	    daemon: string;
	    autostart: boolean;
	    autostartNote: string;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new CuaStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.installed = source["installed"];
	        this.path = source["path"];
	        this.version = source["version"];
	        this.daemon = source["daemon"];
	        this.autostart = source["autostart"];
	        this.autostartNote = source["autostartNote"];
	        this.message = source["message"];
	    }
	}
	export class ExportResult {
	    ok: boolean;
	    path: string;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new ExportResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ok = source["ok"];
	        this.path = source["path"];
	        this.message = source["message"];
	    }
	}
	export class HubActionResult {
	    ok: boolean;
	    message: string;
	    id: string;
	
	    static createFrom(source: any = {}) {
	        return new HubActionResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ok = source["ok"];
	        this.message = source["message"];
	        this.id = source["id"];
	    }
	}
	export class HubAuditEntry {
	    ts: number;
	    timeLabel: string;
	    session: string;
	    host: string;
	    action: string;
	    paramsDigest: string;
	    durationMs: number;
	    exitCode: number;
	
	    static createFrom(source: any = {}) {
	        return new HubAuditEntry(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ts = source["ts"];
	        this.timeLabel = source["timeLabel"];
	        this.session = source["session"];
	        this.host = source["host"];
	        this.action = source["action"];
	        this.paramsDigest = source["paramsDigest"];
	        this.durationMs = source["durationMs"];
	        this.exitCode = source["exitCode"];
	    }
	}
	export class HubAuditList {
	    running: boolean;
	    entries: HubAuditEntry[];
	    message: string;
	    limit: number;
	    host: string;
	    action: string;
	
	    static createFrom(source: any = {}) {
	        return new HubAuditList(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.running = source["running"];
	        this.entries = this.convertValues(source["entries"], HubAuditEntry);
	        this.message = source["message"];
	        this.limit = source["limit"];
	        this.host = source["host"];
	        this.action = source["action"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class HubConfig {
	    port: number;
	    baseUrl: string;
	    token: string;
	    tokenMask: string;
	    tokenConfigured: boolean;
	    failThreshold: number;
	    failWindow: string;
	    lockout: string;
	    trustedProxies: string[];
	    publicUrl: string;
	    configPath: string;
	    running: boolean;
	    stateLabel: string;
	    message: string;
	    source: string;
	    last_saved_at: string;
	
	    static createFrom(source: any = {}) {
	        return new HubConfig(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.port = source["port"];
	        this.baseUrl = source["baseUrl"];
	        this.token = source["token"];
	        this.tokenMask = source["tokenMask"];
	        this.tokenConfigured = source["tokenConfigured"];
	        this.failThreshold = source["failThreshold"];
	        this.failWindow = source["failWindow"];
	        this.lockout = source["lockout"];
	        this.trustedProxies = source["trustedProxies"];
	        this.publicUrl = source["publicUrl"];
	        this.configPath = source["configPath"];
	        this.running = source["running"];
	        this.stateLabel = source["stateLabel"];
	        this.message = source["message"];
	        this.source = source["source"];
	        this.last_saved_at = source["last_saved_at"];
	    }
	}
	export class HubNode {
	    id: string;
	    name: string;
	    platform: string;
	    status: string;
	    statusLabel: string;
	    online: boolean;
	    approved: boolean;
	    builtin: boolean;
	    invocations: number;
	    caps: string[];
	    disabledCaps: string[];
	    tags: string[];
	    capsCount: number;
	    lastSeen: number;
	    lastSeenLabel: string;
	    ip: string;
	    ipNote: string;
	    canApprove: boolean;
	    canReject: boolean;
	    canRemove: boolean;
	    removeHint: string;
	
	    static createFrom(source: any = {}) {
	        return new HubNode(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.platform = source["platform"];
	        this.status = source["status"];
	        this.statusLabel = source["statusLabel"];
	        this.online = source["online"];
	        this.approved = source["approved"];
	        this.builtin = source["builtin"];
	        this.invocations = source["invocations"];
	        this.caps = source["caps"];
	        this.disabledCaps = source["disabledCaps"];
	        this.tags = source["tags"];
	        this.capsCount = source["capsCount"];
	        this.lastSeen = source["lastSeen"];
	        this.lastSeenLabel = source["lastSeenLabel"];
	        this.ip = source["ip"];
	        this.ipNote = source["ipNote"];
	        this.canApprove = source["canApprove"];
	        this.canReject = source["canReject"];
	        this.canRemove = source["canRemove"];
	        this.removeHint = source["removeHint"];
	    }
	}
	export class HubNodeList {
	    running: boolean;
	    nodes: HubNode[];
	    message: string;
	    baseUrl: string;
	    total: number;
	    online: number;
	    pending: number;
	    offline: number;
	
	    static createFrom(source: any = {}) {
	        return new HubNodeList(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.running = source["running"];
	        this.nodes = this.convertValues(source["nodes"], HubNode);
	        this.message = source["message"];
	        this.baseUrl = source["baseUrl"];
	        this.total = source["total"];
	        this.online = source["online"];
	        this.pending = source["pending"];
	        this.offline = source["offline"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class HubOverview {
	    running: boolean;
	    stateLabel: string;
	    detail: string;
	    baseUrl: string;
	    version: string;
	    protocol: number;
	    dataDir: string;
	    configPath: string;
	    tokenConfigured: boolean;
	    total: number;
	    online: number;
	    pending: number;
	    offline: number;
	    uptime: string;
	    uptimeSeconds: number;
	    startedAt: string;
	    checkedAt: string;
	
	    static createFrom(source: any = {}) {
	        return new HubOverview(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.running = source["running"];
	        this.stateLabel = source["stateLabel"];
	        this.detail = source["detail"];
	        this.baseUrl = source["baseUrl"];
	        this.version = source["version"];
	        this.protocol = source["protocol"];
	        this.dataDir = source["dataDir"];
	        this.configPath = source["configPath"];
	        this.tokenConfigured = source["tokenConfigured"];
	        this.total = source["total"];
	        this.online = source["online"];
	        this.pending = source["pending"];
	        this.offline = source["offline"];
	        this.uptime = source["uptime"];
	        this.uptimeSeconds = source["uptimeSeconds"];
	        this.startedAt = source["startedAt"];
	        this.checkedAt = source["checkedAt"];
	    }
	}
	export class LogInfo {
	    file: string;
	    path: string;
	    dir: string;
	    size: number;
	    lines: string[];
	    truncated: boolean;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new LogInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.file = source["file"];
	        this.path = source["path"];
	        this.dir = source["dir"];
	        this.size = source["size"];
	        this.lines = source["lines"];
	        this.truncated = source["truncated"];
	        this.message = source["message"];
	    }
	}
	export class Overview {
	    state: string;
	    stateLabel: string;
	    statusDetail: string;
	    hubUrl: string;
	    nodeName: string;
	    nodeId: string;
	    version: string;
	    lastSeen: string;
	    lastSeenLabel: string;
	    lastSeenUnix: number;
	    hubReachable: boolean;
	    hubReachableKnown: boolean;
	    hubVersion: string;
	    hubProtocol: number;
	    tokenConfigured: boolean;
	    dataDir: string;
	    configPath: string;
	
	    static createFrom(source: any = {}) {
	        return new Overview(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.state = source["state"];
	        this.stateLabel = source["stateLabel"];
	        this.statusDetail = source["statusDetail"];
	        this.hubUrl = source["hubUrl"];
	        this.nodeName = source["nodeName"];
	        this.nodeId = source["nodeId"];
	        this.version = source["version"];
	        this.lastSeen = source["lastSeen"];
	        this.lastSeenLabel = source["lastSeenLabel"];
	        this.lastSeenUnix = source["lastSeenUnix"];
	        this.hubReachable = source["hubReachable"];
	        this.hubReachableKnown = source["hubReachableKnown"];
	        this.hubVersion = source["hubVersion"];
	        this.hubProtocol = source["hubProtocol"];
	        this.tokenConfigured = source["tokenConfigured"];
	        this.dataDir = source["dataDir"];
	        this.configPath = source["configPath"];
	    }
	}
	export class PairResult {
	    ok: boolean;
	    message: string;
	    nodeId?: string;
	    tokenTip?: string;
	
	    static createFrom(source: any = {}) {
	        return new PairResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ok = source["ok"];
	        this.message = source["message"];
	        this.nodeId = source["nodeId"];
	        this.tokenTip = source["tokenTip"];
	    }
	}
	export class SaveResult {
	    ok: boolean;
	    message: string;
	    configPath: string;
	
	    static createFrom(source: any = {}) {
	        return new SaveResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ok = source["ok"];
	        this.message = source["message"];
	        this.configPath = source["configPath"];
	    }
	}
	export class ServiceStatus {
	    state: string;
	    pid: number;
	    since: string;
	    detail: string;
	
	    static createFrom(source: any = {}) {
	        return new ServiceStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.state = source["state"];
	        this.pid = source["pid"];
	        this.since = source["since"];
	        this.detail = source["detail"];
	    }
	}
	export class StartHubResult {
	    ok: boolean;
	    running: boolean;
	    message: string;
	    baseUrl: string;
	    elapsedMs: number;
	
	    static createFrom(source: any = {}) {
	        return new StartHubResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ok = source["ok"];
	        this.running = source["running"];
	        this.message = source["message"];
	        this.baseUrl = source["baseUrl"];
	        this.elapsedMs = source["elapsedMs"];
	    }
	}
	export class StartupInfo {
	    ok: boolean;
	    supported: boolean;
	    autostartEnabled: boolean;
	    autostartMatches: boolean;
	    autostartCommand: string;
	    expectedCommand: string;
	    mechanism: string;
	    mechanismLabel: string;
	    detected: string;
	    startMinimized: boolean;
	    crashRestart: boolean;
	    crashRestartSupported: boolean;
	    crashRestartDetail: string;
	    idlePauseMinutes: number;
	    startupDelaySeconds: number;
	    registryPath: string;
	    nodeExe: string;
	    message: string;
	    settingsFile: string;
	    autostartValueName: string;
	
	    static createFrom(source: any = {}) {
	        return new StartupInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ok = source["ok"];
	        this.supported = source["supported"];
	        this.autostartEnabled = source["autostartEnabled"];
	        this.autostartMatches = source["autostartMatches"];
	        this.autostartCommand = source["autostartCommand"];
	        this.expectedCommand = source["expectedCommand"];
	        this.mechanism = source["mechanism"];
	        this.mechanismLabel = source["mechanismLabel"];
	        this.detected = source["detected"];
	        this.startMinimized = source["startMinimized"];
	        this.crashRestart = source["crashRestart"];
	        this.crashRestartSupported = source["crashRestartSupported"];
	        this.crashRestartDetail = source["crashRestartDetail"];
	        this.idlePauseMinutes = source["idlePauseMinutes"];
	        this.startupDelaySeconds = source["startupDelaySeconds"];
	        this.registryPath = source["registryPath"];
	        this.nodeExe = source["nodeExe"];
	        this.message = source["message"];
	        this.settingsFile = source["settingsFile"];
	        this.autostartValueName = source["autostartValueName"];
	    }
	}
	export class TestResult {
	    ok: boolean;
	    message: string;
	    latencyMs: number;
	
	    static createFrom(source: any = {}) {
	        return new TestResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ok = source["ok"];
	        this.message = source["message"];
	        this.latencyMs = source["latencyMs"];
	    }
	}
	export class TokenResetResult {
	    ok: boolean;
	    token: string;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new TokenResetResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ok = source["ok"];
	        this.token = source["token"];
	        this.message = source["message"];
	    }
	}
	export class UninstallInfo {
	    available: boolean;
	    scriptPath: string;
	    mode: string;
	    detail: string;
	
	    static createFrom(source: any = {}) {
	        return new UninstallInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.available = source["available"];
	        this.scriptPath = source["scriptPath"];
	        this.mode = source["mode"];
	        this.detail = source["detail"];
	    }
	}
	export class UpdateChannelOption {
	    name: string;
	    label: string;
	    current: boolean;
	
	    static createFrom(source: any = {}) {
	        return new UpdateChannelOption(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.label = source["label"];
	        this.current = source["current"];
	    }
	}
	export class UpdateInfo {
	    current: string;
	    latest: string;
	    available: boolean;
	    publishedAt: string;
	    notes: string;
	    downloadUrl: string;
	    source: string;
	    channel: string;
	    message: string;
	    checkedAt: string;
	
	    static createFrom(source: any = {}) {
	        return new UpdateInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.current = source["current"];
	        this.latest = source["latest"];
	        this.available = source["available"];
	        this.publishedAt = source["publishedAt"];
	        this.notes = source["notes"];
	        this.downloadUrl = source["downloadUrl"];
	        this.source = source["source"];
	        this.channel = source["channel"];
	        this.message = source["message"];
	        this.checkedAt = source["checkedAt"];
	    }
	}
	export class UpdateMirrorOption {
	    name: string;
	    label: string;
	    baseUrl: string;
	    current: boolean;
	
	    static createFrom(source: any = {}) {
	        return new UpdateMirrorOption(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.label = source["label"];
	        this.baseUrl = source["baseUrl"];
	        this.current = source["current"];
	    }
	}
	export class UpdateMirrorInfo {
	    mirror: string;
	    configured: string;
	    valid: boolean;
	    options: UpdateMirrorOption[];
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new UpdateMirrorInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.mirror = source["mirror"];
	        this.configured = source["configured"];
	        this.valid = source["valid"];
	        this.options = this.convertValues(source["options"], UpdateMirrorOption);
	        this.message = source["message"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	export class UpdateOptionsInfo {
	    ok: boolean;
	    autoCheckUpdate: boolean;
	    channel: string;
	    configured: string;
	    valid: boolean;
	    channels: UpdateChannelOption[];
	    configPath: string;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new UpdateOptionsInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ok = source["ok"];
	        this.autoCheckUpdate = source["autoCheckUpdate"];
	        this.channel = source["channel"];
	        this.configured = source["configured"];
	        this.valid = source["valid"];
	        this.channels = this.convertValues(source["channels"], UpdateChannelOption);
	        this.configPath = source["configPath"];
	        this.message = source["message"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class UpdateResult {
	    ok: boolean;
	    message: string;
	    previous: string;
	    updated: string;
	    nodeRestarted: boolean;
	
	    static createFrom(source: any = {}) {
	        return new UpdateResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ok = source["ok"];
	        this.message = source["message"];
	        this.previous = source["previous"];
	        this.updated = source["updated"];
	        this.nodeRestarted = source["nodeRestarted"];
	    }
	}
	export class VersionInfo {
	    current: string;
	    protocol: number;
	    os: string;
	    arch: string;
	    exePath: string;
	    dataDir: string;
	    goVersion: string;
	    license: string;
	    configPath: string;
	    logDir: string;
	
	    static createFrom(source: any = {}) {
	        return new VersionInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.current = source["current"];
	        this.protocol = source["protocol"];
	        this.os = source["os"];
	        this.arch = source["arch"];
	        this.exePath = source["exePath"];
	        this.dataDir = source["dataDir"];
	        this.goVersion = source["goVersion"];
	        this.license = source["license"];
	        this.configPath = source["configPath"];
	        this.logDir = source["logDir"];
	    }
	}

}

