// Gerätetabelle: Status, Nachrichten, mittlerer Abstand, zuletzt gesehen; Klick öffnet den Verlauf.
import { API, getJSON, fmtNum, fmtDuration, el, HTTPError } from './api.js';
import { deviceChart } from './charts.js';

const STATUS = {
    ok: ['OK', 'bg-emerald-100 text-emerald-800 dark:bg-emerald-900/40 dark:text-emerald-300'],
    silent: ['Silent', 'bg-amber-100 text-amber-800 dark:bg-amber-900/40 dark:text-amber-300'],
    offline: ['Offline', 'bg-rose-100 text-rose-800 dark:bg-rose-900/40 dark:text-rose-300'],
    unknown: ['Not seen', 'bg-slate-200 text-slate-600 dark:bg-slate-800 dark:text-slate-400'],
};
// Auffällige zuerst (schweigt plötzlich), dann nach Name. Offline-Geräte stehen eingeklappt am Ende:
// meist ausgesteckt oder abgebaut — dauerhaft oben verdrängten sie die laufenden Geräte.
const ORDER = { silent: 0, unknown: 1, ok: 2, offline: 3 };
const OFFLINE_KEY = 'devices.showOffline';

let open = null; // Schlüssel des aufgeklappten Geräts
let ctx = null;
let showOffline = (() => { try { return localStorage.getItem(OFFLINE_KEY) === '1'; } catch { return false; } })();

export async function loadDevices(c) {
    ctx = c;
    const box = document.getElementById('devices');
    const summary = document.getElementById('device-summary');
    let list;
    try {
        list = (await getJSON(`${API}/devices`)).devices;
    } catch (err) {
        const locked = err instanceof HTTPError && (err.status === 401 || err.status === 403);
        box.replaceChildren(el('p', { class: 'text-slate-500 dark:text-slate-400' },
            locked ? 'Device statistics require sign-in (Live tab).' : 'Device statistics are not available.'));
        summary.textContent = '';
        return;
    }
    if (list.length === 0) {
        box.replaceChildren(el('p', { class: 'text-slate-500 dark:text-slate-400' }, 'No Zigbee devices seen yet. They appear once zigbee2mqtt publishes bridge/devices or a device reports.'));
        summary.textContent = '';
        return;
    }
    const count = (s) => list.filter((d) => d.status === s).length;
    summary.textContent = `${list.length} devices · ${count('ok')} OK · ${count('silent')} silent · ${count('offline')} offline`;
    list.sort((a, b) => ORDER[a.status] - ORDER[b.status] || a.name.localeCompare(b.name));
    const periodKey = ctx.range.days === 1 ? 'today' : ctx.range.days === 7 ? 'week' : 'month';
    const periodLabel = { today: 'Today', week: '7 days', month: '30 days' }[periodKey];
    box.replaceChildren(el('table', { class: 'w-full min-w-[48rem]' },
        el('thead', {}, el('tr', { class: 'table-head' },
            ['Device', 'Model', 'Status', periodLabel, 'Every', 'Last seen', 'Battery', 'Link'].map((h, i) =>
                el('th', { class: `py-1.5 pr-4 ${i >= 3 ? 'text-right' : ''}` }, h)))),
        el('tbody', {}, [
            ...list.filter((d) => d.status !== 'offline').flatMap((d) => row(d, periodKey)),
            ...offlineGroup(list.filter((d) => d.status === 'offline'), periodKey),
        ])));
}

// offlineGroup: Kopfzeile zum Auf-/Zuklappen, darunter die Offline-Geräte (nur aufgeklappt).
function offlineGroup(offline, periodKey) {
    if (!offline.length) return [];
    const head = el('tr', { class: 'table-row cursor-pointer select-none hover:bg-slate-50 dark:hover:bg-slate-800/40' },
        el('td', { colspan: 8, class: 'py-2 text-sm text-slate-500 dark:text-slate-400' },
            el('button', { type: 'button', class: 'font-medium', 'aria-expanded': String(showOffline) },
                `${showOffline ? '▾' : '▸'} ${offline.length} offline device${offline.length === 1 ? '' : 's'}`),
            showOffline ? '' : ' — click to show'));
    head.addEventListener('click', () => {
        showOffline = !showOffline;
        try { localStorage.setItem(OFFLINE_KEY, showOffline ? '1' : '0'); } catch { /* ohne Speicher: nur bis zum Neuladen */ }
        loadDevices(ctx);
    });
    return [head, ...(showOffline ? offline.flatMap((d) => row(d, periodKey)) : [])];
}

// keyOf: Schlüssel im Verlauf; gleiche Namen in zwei Netzen sind zwei Geräte.
const keyOf = (d) => d.key || d.name;

function row(d, periodKey) {
    const network = d.network_name || d.network;
    const [label, cls] = STATUS[d.status] || STATUS.unknown;
    const age = d.last_seen ? (Date.now() - Date.parse(d.last_seen)) / 1000 : null;
    const tr = el('tr', { class: 'table-row cursor-pointer hover:bg-slate-50 dark:hover:bg-slate-800/40', title: d.ieee || '' },
        el('td', { class: 'py-1.5 pr-4 font-medium' }, d.name,
            network ? el('div', { class: 'text-xs text-slate-500 dark:text-slate-400' }, `Network ${network}`) : ''),
        el('td', { class: 'py-1.5 pr-4 text-slate-500 dark:text-slate-400' }, [d.vendor, d.model].filter(Boolean).join(' ') || '–'),
        el('td', { class: 'py-1.5 pr-4' }, el('span', { class: `pill ${cls}` }, label)),
        el('td', { class: 'py-1.5 pr-4 text-right tabular-nums' }, fmtNum(d.messages[periodKey])),
        el('td', { class: 'py-1.5 pr-4 text-right tabular-nums' }, d.avg_interval_s ? fmtDuration(d.avg_interval_s) : '–'),
        el('td', { class: 'py-1.5 pr-4 text-right tabular-nums' }, age == null ? '–' : `${fmtDuration(age)} ago`),
        el('td', { class: 'py-1.5 pr-4 text-right tabular-nums' }, d.battery != null ? `${d.battery} %` : '–'),
        el('td', { class: 'py-1.5 text-right tabular-nums' }, d.linkquality ?? '–'));
    const chart = el('div', {});
    const detail = el('tr', { class: open === keyOf(d) ? '' : 'hidden' }, el('td', { colspan: 8, class: 'pb-3' }, [
        rhythm(d.own_rhythm ? 'All messages' : 'Rhythm', d.rhythm), rhythm('Without button presses', d.own_rhythm), chart]));
    tr.addEventListener('click', () => {
        open = open === keyOf(d) ? null : keyOf(d);
        document.querySelectorAll('#devices tbody tr.detail-open').forEach((x) => x.classList.add('hidden'));
        if (open) { detail.classList.remove('hidden'); detail.classList.add('detail-open'); showHistory(d, chart); }
    });
    if (open === keyOf(d)) { detail.classList.add('detail-open'); queueMicrotask(() => showHistory(d, chart)); }
    return [tr, detail];
}

const CAUSES = { proxy: 'proxy not running', bridge: 'zigbee2mqtt offline', shared: 'several devices silent' };

// rhythm: üblicher Abstand und die längsten Lücken; Ausfälle, für die das Gerät nichts kann, extra.
function rhythm(label, r) {
    if (!r) return '';
    const usual = r.typical_s
        ? `half of the messages within ${fmtDuration(r.typical_s)}, 95 % within ${fmtDuration(r.usual_max_s)}` : 'too few messages yet';
    const list = (gaps) => gaps.map((g) => {
        const length = fmtDuration((Date.parse(g.to) - Date.parse(g.from)) / 1000);
        const cause = CAUSES[g.cause] ? `, ${CAUSES[g.cause]}` : '';
        return `${length} (${new Date(g.from).toLocaleString()}${cause})`;
    }).join(' · ');
    const line = (text) => el('p', { class: 'mb-1 text-xs text-slate-500 dark:text-slate-400' }, text);
    return el('div', {}, [
        line(`${label} since ${new Date(r.since).toLocaleString()}: ${usual}`),
        r.gaps.length ? line(`Longest gaps: ${list(r.gaps)}`) : '',
        r.outages.length ? line(`Not caused by the device: ${list(r.outages)}`) : '',
    ]);
}

// showHistory: Tag und Woche stundenweise, Monat und Jahr tageweise.
async function showHistory(d, cell) {
    const { range, from, to } = ctx;
    const q = new URLSearchParams({ name: keyOf(d) });
    const hourly = range.days <= 7;
    if (hourly) q.set('from', new Date(from).toISOString()); else q.set('days', range.days);
    cell.replaceChildren(el('p', { class: 'text-xs text-slate-400' }, 'Loading…'));
    try {
        const h = await getJSON(`${API}/devices/history?${q}`);
        const box = el('div', { class: 'rounded-lg bg-slate-50 p-2 dark:bg-slate-950/50' });
        cell.replaceChildren(el('p', { class: 'mb-1 text-xs text-slate-500 dark:text-slate-400' },
            `Messages per ${hourly ? 'hour' : 'day'} — ${d.name}`), box);
        deviceChart(box, { points: h.points, from, to, slotMs: hourly ? 3600e3 : 86400e3 });
    } catch (err) {
        cell.replaceChildren(el('p', { class: 'text-xs text-rose-600' }, String(err.message || err)));
    }
}
