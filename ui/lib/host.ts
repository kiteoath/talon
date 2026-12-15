// Thin, defensive access to the Wails host bindings.
// Every page goes through callHost(), so a missing window.go or a missing
// method can never fail silently.

export function getWailsApp(): any {
	try {
		const g: any = globalThis as any
		const w: any = g.window || g
		const go = w.go
		if (go && go.main && go.main.App) {
			return go.main.App
		}
	} catch (e) {
		// Accessing window can throw in a locked-down webview; treat it as no host.
	}
	return null
}

export function hasWailsHost(): boolean {
	return getWailsApp() !== null
}

export function callHost<T>(method: string, ...args: any[]): Promise<T> {
	const app = getWailsApp()
	if (!app) {
		return Promise.reject(new Error('当前窗口无法连接 Talon 后台。请从系统托盘的 Talon 菜单选择「设置」重新打开。'))
	}
	const fn = app[method]
	if (typeof fn !== 'function') {
		return Promise.reject(new Error('Talon 后台不支持此操作，请升级到最新版本。'))
	}
	try {
		return Promise.resolve(fn.apply(app, args) as T)
	} catch (e) {
		return Promise.reject(e)
	}
}

export function errorText(e: any): string {
	if (e === null || e === undefined) {
		return '未知错误'
	}
	if (typeof e === 'string') {
		return e
	}
	if (e.message) {
		return String(e.message)
	}
	try {
		return JSON.stringify(e)
	} catch (err) {
		return String(e)
	}
}

export function textOr(value: any, fallback: string): string {
	if (value === null || value === undefined) {
		return fallback
	}
	const s = String(value)
	if (s.trim() === '') {
		return fallback
	}
	return s
}

export function formatBytes(n: number): string {
	if (!n || n < 0) {
		return '0 B'
	}
	if (n >= 1024 * 1024) {
		return (n / (1024 * 1024)).toFixed(1) + ' MB'
	}
	if (n >= 1024) {
		return (n / 1024).toFixed(1) + ' KB'
	}
	return String(n) + ' B'
}

// XXXX-XXXX, uppercase, ignores anything that is not a hex digit.
export function formatPairCode(raw: string): string {
	const hex = String(raw || '')
		.toUpperCase()
		.replace(/[^0-9A-F]/g, '')
		.slice(0, 8)
	if (hex.length <= 4) {
		return hex
	}
	return hex.slice(0, 4) + '-' + hex.slice(4)
}

export function isValidPairCode(code: string): boolean {
	return /^[0-9A-F]{4}-[0-9A-F]{4}$/.test(String(code || ''))
}

export function isValidHub(raw: string): boolean {
	const s = String(raw || '').trim()
	if (!/^wss?:\/\//i.test(s)) {
		return false
	}
	try {
		const rest = s.replace(/^wss?:\/\//i, '')
		return rest.length > 0 && rest.indexOf('/') !== 0
	} catch (e) {
		return false
	}
}
