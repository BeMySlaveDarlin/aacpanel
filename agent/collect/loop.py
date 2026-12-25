"""Main loop: sampling, snapshot assembly and an atomic write."""
import json
import os
import sys
import threading
import time

import asked
import briefs
import pages
import chat
import contours
import held
import notes
import paths
import projects
import reviews
import seen
import usage_link

import agent

from .limits import limits
from .metrics import cpu_jiffies, disks, mem_info, net_counters, net_link, read
from .procs import proc_sample, proc_top
from .thermal import temperatures
from .workers import (models_snapshot, probe_worker, probes_snapshot,
                      sessions_worker)


def write_state(state):
    os.makedirs(os.path.dirname(agent.STATE_PATH), exist_ok=True)
    tmp = agent.STATE_PATH + ".tmp"
    with open(tmp, "w", encoding="utf-8") as f:
        json.dump(state, f, ensure_ascii=False)
    os.replace(tmp, agent.STATE_PATH)
    os.chmod(agent.STATE_PATH, 0o644)


def main():
    # The host supplies its boot identity; a container's proc mount may be
    # substituted by its runtime and must not decide whether sessions died.
    boot_id = read("/proc/sys/kernel/random/boot_id").strip()
    prev_cpu = cpu_jiffies()
    prev_net = net_counters()
    prev_procs = proc_sample()
    prev_at = time.monotonic()

    disk = projects.scan()
    disk_at = time.monotonic()

    sess = {"at": 0, "sessions": [], "notes": [], "accountRuns": []}
    sess_lock = threading.Lock()
    publish = threading.Event()
    threading.Thread(target=sessions_worker, args=(sess, sess_lock, publish), daemon=True).start()

    probes = {"at": 0, "items": []}
    probes_lock = threading.Lock()
    threading.Thread(target=probe_worker, args=(probes, probes_lock), daemon=True).start()

    threading.Thread(target=chat.worker, daemon=True).start()

    threading.Thread(target=asked.worker, daemon=True).start()

    threading.Thread(target=notes.worker, daemon=True).start()

    threading.Thread(target=briefs.worker, daemon=True).start()

    threading.Thread(target=pages.worker, daemon=True).start()

    threading.Thread(target=reviews.worker, daemon=True).start()

    threading.Thread(target=seen.worker, daemon=True).start()

    threading.Thread(target=usage_link.worker, daemon=True).start()

    while True:
        # The session pass sets the pace, so its rows go out as soon as they are
        # read. A tick of the same length would write a second snapshot beside
        # each pass; the longer one keeps the metrics going when a pass is stuck.
        publish.wait(2 * agent.INTERVAL)
        publish.clear()
        now = time.monotonic()
        elapsed = max(now - prev_at, 0.001)

        cur_cpu = cpu_jiffies()
        busy_delta = cur_cpu[0] - prev_cpu[0]
        total_delta = cur_cpu[1] - prev_cpu[1]
        cpu_pct = round(busy_delta / total_delta * 100, 1) if total_delta > 0 else 0.0
        prev_cpu = cur_cpu

        cur_net = net_counters()
        nets = []
        for name, (rx, tx) in cur_net.items():
            prx, ptx = prev_net.get(name, (rx, tx))
            nets.append({
                "name": name,
                "rx": rx,
                "tx": tx,
                "rxRate": max(0, int((rx - prx) / elapsed)),
                "txRate": max(0, int((tx - ptx) / elapsed)),
                **net_link(name),
            })
        prev_net = cur_net

        cur_procs = proc_sample()
        procs = proc_top(prev_procs, cur_procs, elapsed)
        prev_procs = cur_procs

        prev_at = now

        if now - disk_at >= agent.DISK_EVERY:
            disk = projects.scan()
            disk_at = now

        with sess_lock:
            sess_snapshot = dict(sess)

        load1, load5, load15 = read("/proc/loadavg").split()[:3]
        stamp = time.time()
        state = {
            "bootId": boot_id,
            "at": int(stamp),
            # A snapshot woken by an action comes within the second of the
            # one before it: the screen tells them apart by the milliseconds.
            "atMs": int(stamp * 1000),
            "host": {
                # The agents the install chose, None where it named none and
                # every agent is served: the screens offer to start those alone.
                "agents": contours.agents(),
                "cpuPct": cpu_pct,
                "cpus": os.cpu_count() or 1,
                "home": os.path.expanduser("~"),
                # The layout of the panel's root: on 1 the working contours
                # hold accounts, and the screens offer them; on 0 they do not.
                "layout": paths.layout(),
                "load": [float(load1), float(load5), float(load15)],
                "uptime": int(float(read("/proc/uptime").split()[0])),
                **temperatures(),
                "mem": mem_info(),
                "disks": disks(),
                "net": sorted(nets, key=lambda n: -(n["rxRate"] + n["txRate"])),
            },
            "sessions": sess_snapshot["sessions"],
            "sessionNotes": sess_snapshot["notes"],
            "sessionsAt": sess_snapshot["at"],
            "accountRuns": sess_snapshot["accountRuns"],
            "projects": disk,
            "procs": procs,
            "limits": limits(),
            "profiles": contours.described(),
            "signIns": contours.sign_ins(),
            "tokenSignIns": contours.token_sign_ins(),
            "models": models_snapshot(),
            "probes": probes_snapshot(probes, probes_lock),
            "codexReleases": held.codex_releases(),
            "agyReleases": held.agy_releases(),
            "programs": held.programs(),
        }
        try:
            write_state(state)
        except OSError as e:
            print(f"aacpanel-agent: could not write {agent.STATE_PATH}: {e}", file=sys.stderr, flush=True)
