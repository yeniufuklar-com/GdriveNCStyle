// Pure rules of the NCommander progress bar (no DOM, no Wails).

export function formatElapsed(ms) {
    const sec = Math.max(0, Math.floor((Number(ms) || 0) / 1000));
    const pad = (n) => String(n).padStart(2, '0');
    const h = Math.floor(sec / 3600);
    const tail = `${pad(Math.floor(sec / 60) % 60)}:${pad(sec % 60)}`;
    return h > 0 ? `${h}:${tail}` : tail;
}

// File line of a running job's progress event; null leaves the line as it is
// (a stop is pending, or the event names no file).
export function progressFileLine(p, { stopping, elapsedMs }, tf) {
    if (stopping) return null;
    if (p.server_to_server) {
        return tf('nc_status_server_to_server', 'Sunucudan sunucuya aktarılıyor ({time}, {count} dosya)',
            { time: formatElapsed(elapsedMs), count: p.running_files || p.active_workers || 0 });
    }
    return p.current_file || null;
}

// Stop button: shows the stopping state at once, takes it back if the call fails.
export async function requestStop(state, { call, showStopping, showFailed }) {
    state.stopping = true;
    showStopping();
    try {
        await call();
    } catch (err) {
        state.stopping = false;
        showFailed(err);
    }
}
