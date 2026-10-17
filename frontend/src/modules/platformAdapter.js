// frontend/src/modules/platformAdapter.js
// Platform Adapter Bridge: Detects environment (Wails Desktop vs Capacitor Android vs Web)
// and ensures seamless, non-breaking execution across all target platforms.

import { Capacitor } from '@capacitor/core';

export const Platform = {
    WAILS: 'wails',
    ANDROID: 'android',
    IOS: 'ios',
    WEB: 'web'
};

/**
 * Check if running inside Wails desktop environment
 */
export function isWails() {
    return typeof window !== 'undefined' && 
           typeof window.runtime !== 'undefined' && 
           typeof window.go !== 'undefined';
}

/**
 * Check if running inside Capacitor native container (Android or iOS)
 */
export function isCapacitor() {
    return typeof Capacitor !== 'undefined' && Capacitor.isNativePlatform();
}

/**
 * Check specifically if running on Android
 */
export function isAndroid() {
    return typeof Capacitor !== 'undefined' && Capacitor.getPlatform() === 'android';
}

/**
 * Get current platform identifier string
 */
export function getPlatform() {
    if (isAndroid()) return Platform.ANDROID;
    if (isWails()) return Platform.WAILS;
    if (isCapacitor()) return Capacitor.getPlatform();
    return Platform.WEB;
}

/**
 * Call Wails App method or fallback safely on non-desktop platforms
 */
export async function callApp(method, ...args) {
    if (isWails() && window.go?.main?.App?.[method]) {
        return window.go.main.App[method](...args);
    }
    
    // Android / Web Fallbacks
    console.warn(`[PlatformAdapter] callApp('${method}') called on ${getPlatform()} environment`);
    
    // Default safe mocks for Android / Web testing
    switch (method) {
        case 'GetConfig':
            return {
                download_path: '/storage/emulated/0/Download',
                sync_enabled: false,
                theme: 'retro',
                language: 'tr',
                concurrent_workers: 2,
                max_speed_mbps: 0
            };
        case 'GetLanguageFile':
            return '{}';
        case 'EnsureAuthenticated':
            return { authenticated: false, message: 'Android yerel oturum modu' };
        case 'NCListDirectory':
            return { path: args[0] || '/', entries: [], error: '' };
        default:
            return null;
    }
}

/**
 * Polyfill window.runtime and window.go if running outside Wails
 * to prevent runtime crashes when modules import from wailsjs.
 */
export function initPlatformBridge() {
    if (typeof window === 'undefined') return;

    if (!window.runtime) {
        window.runtime = {
            LogPrint: (msg) => console.log('[Runtime Log]', msg),
            LogTrace: (msg) => console.trace('[Runtime Trace]', msg),
            LogDebug: (msg) => console.debug('[Runtime Debug]', msg),
            LogInfo: (msg) => console.info('[Runtime Info]', msg),
            LogWarning: (msg) => console.warn('[Runtime Warning]', msg),
            LogError: (msg) => console.error('[Runtime Error]', msg),
            LogFatal: (msg) => console.error('[Runtime Fatal]', msg),
            EventsOn: (event, cb) => {
                window.addEventListener(`wails:${event}`, (e) => cb(e.detail));
                return () => {};
            },
            EventsOnce: (event, cb) => {
                const handler = (e) => cb(e.detail);
                window.addEventListener(`wails:${event}`, handler, { once: true });
                return () => {};
            },
            EventsOnMultiple: () => () => {},
            EventsEmit: (event, data) => {
                window.dispatchEvent(new CustomEvent(`wails:${event}`, { detail: data }));
            },
            WindowSetTitle: (title) => {
                document.title = title;
            },
            OnFileDrop: () => () => {},
            OnFileDropOff: () => {},
            BrowserOpenURL: (url) => window.open(url, '_blank')
        };
    }

    if (!window.go) {
        window.go = {
            main: {
                App: new Proxy({}, {
                    get: (target, prop) => {
                        return (...args) => callApp(prop, ...args);
                    }
                })
            }
        };
    }

    console.log(`[PlatformAdapter] Initialized. Platform: ${getPlatform()}`);
}
