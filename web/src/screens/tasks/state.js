export const SUMMARY_PREFS_KEY = "aacpanel.tasks.summary.prefs";

export function periodRange(period, now = new Date()) {
    const today = new Date(now.getFullYear(), now.getMonth(), now.getDate());
    const from = new Date(today);
    const until = new Date(today);
    until.setDate(until.getDate() + 1);
    if (period === "yesterday") {
        from.setDate(from.getDate() - 1);
        until.setDate(until.getDate() - 1);
    } else if (period === "week") from.setDate(from.getDate() - 6);
    return { from, until };
}

export function localDateString(date = new Date()) {
    const y = date.getFullYear();
    const m = String(date.getMonth() + 1).padStart(2, "0");
    const d = String(date.getDate()).padStart(2, "0");
    return `${y}-${m}-${d}`;
}

export function parseLocalDate(str) {
    const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(String(str || "").trim());
    if (!match) return null;
    const y = Number(match[1]);
    const m = Number(match[2]);
    const d = Number(match[3]);
    const dt = new Date(y, m - 1, d);
    if (dt.getFullYear() !== y || dt.getMonth() !== m - 1 || dt.getDate() !== d) return null;
    return dt;
}

export function localDayWindow(dateStr) {
    const start = parseLocalDate(dateStr);
    if (!start) return null;
    const end = new Date(start.getFullYear(), start.getMonth(), start.getDate() + 1);
    return { from: start.toISOString(), until: end.toISOString() };
}

export function recentLocalDays(count = 14, now = new Date()) {
    const out = [];
    const base = new Date(now.getFullYear(), now.getMonth(), now.getDate());
    for (let i = 0; i < count; i += 1) {
        const dt = new Date(base.getFullYear(), base.getMonth(), base.getDate() - i);
        out.push({
            date: localDateString(dt),
            weekday: dt.toLocaleDateString("en-US", { weekday: "short" }),
            day: dt.getDate(),
            today: i === 0,
        });
    }
    return out;
}

export function summaryPeriodParams({ mode, rangeFrom, rangeTo, days, now = new Date() }) {
    if (mode === "today" || mode === "yesterday" || mode === "week") {
        const range = periodRange(mode, now);
        return {
            mode,
            from: range.from.toISOString(),
            until: range.until.toISOString(),
            windows: [],
            days: [],
            valid: true,
            reason: "",
        };
    }
    if (mode === "since_last") {
        // Send today's local window as the fallback when the contour has no
        // voiced stand-up mark yet.
        const fallback = periodRange("today", now);
        return {
            mode: "since_last",
            from: fallback.from.toISOString(),
            until: fallback.until.toISOString(),
            windows: [],
            days: [],
            valid: true,
            reason: "",
        };
    }
    if (mode === "range") {
        const start = parseLocalDate(rangeFrom);
        const end = parseLocalDate(rangeTo);
        if (!start || !end) {
            return { mode: "range", valid: false, reason: "Pick both start and end dates." };
        }
        if (start > end) {
            return { mode: "range", valid: false, reason: "Start date must not be after end date." };
        }
        const until = new Date(end.getFullYear(), end.getMonth(), end.getDate() + 1);
        return {
            mode: "range",
            from: start.toISOString(),
            until: until.toISOString(),
            windows: [],
            days: [],
            valid: true,
            reason: "",
        };
    }
    if (mode === "days") {
        const uniq = [...new Set((days || []).map((d) => String(d || "").trim()).filter((d) => parseLocalDate(d)))].sort();
        if (uniq.length === 0) {
            return { mode: "days", valid: false, reason: "Pick at least one day." };
        }
        if (uniq.length > 31) {
            return { mode: "days", valid: false, reason: "Pick at most 31 days at a time." };
        }
        return {
            mode: "days",
            from: "",
            until: "",
            windows: uniq.map(localDayWindow),
            days: uniq,
            valid: true,
            reason: "",
        };
    }
    return { mode: "today", valid: false, reason: "Unknown period." };
}

export function summaryQueryString(contour, period) {
    const query = new URLSearchParams();
    query.set("contour", String(contour));
    query.set("mode", period.mode);
    if (period.mode === "days") {
        for (const w of period.windows || []) {
            query.append("window", `${w.from},${w.until}`);
        }
        if ((period.days || []).length > 0) {
            query.set("days", period.days.join(","));
        }
    } else {
        if (period.from) query.set("from", period.from);
        if (period.until) query.set("until", period.until);
    }
    return query.toString();
}

export function loadSummaryPrefs() {
    try {
        const raw = JSON.parse(window.localStorage.getItem(SUMMARY_PREFS_KEY) || "null");
        if (!raw || typeof raw !== "object") return {};
        return {
            contour: Number.isInteger(raw.contour) && raw.contour > 0 ? raw.contour : 0,
            mode: typeof raw.mode === "string" ? raw.mode : "",
            agent: typeof raw.agent === "string" ? raw.agent : "",
            models: raw.models && typeof raw.models === "object" ? raw.models : {},
            efforts: raw.efforts && typeof raw.efforts === "object" ? raw.efforts : {},
        };
    } catch {
        return {};
    }
}

export function saveSummaryPrefs(prefs) {
    try {
        window.localStorage.setItem(SUMMARY_PREFS_KEY, JSON.stringify(prefs));
    } catch {
    }
}

export function within(at, period) {
    if (!at) return false;
    const range = periodRange(period);
    const value = new Date(at);
    return value >= range.from && value < range.until;
}

export function age(at) {
    if (!at) return "undated";
    const days = Math.max(0, Math.floor((Date.now() - new Date(at).getTime()) / 86400000));
    return days === 0 ? "today" : `${days}d`;
}

export function eventDate(event) {
    const date = new Date(event.at);
    if (event.precision === "date") return date.toLocaleDateString("en-GB", { day: "2-digit", month: "short", timeZone: "UTC" });
    return date.toLocaleString("en-GB", { day: "2-digit", month: "short", hour: "2-digit", minute: "2-digit" });
}

export function eventWords(event) {
    if (event.kind === "status_changed") return `${event.payload.from} → ${event.payload.to}`;
    return { created: "Created", changed: "Changed", closed: event.payload.status === "cancelled" ? "Cancelled" : "Closed" }[event.kind] || event.kind;
}
