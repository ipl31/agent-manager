#!/usr/bin/env python3
"""Tabulate latency.py results: one column per binary, one row per metric.

usage: summarize.py <results directory or json files...>

Latencies pool every keystroke of every repeat of a binary (so p99 is over
all of them); CPU and byte rates are the median of the repeats, with the
range in brackets when there is more than one. Results under one label that
are of different binaries or workloads are refused, not pooled.
"""
import glob
import json
import os
import statistics
import sys
from collections import defaultdict


def pct(values, q):
    ordered = sorted(values)
    if not ordered:
        return float("nan")
    pos = (len(ordered) - 1) * q
    lo = int(pos)
    hi = min(lo + 1, len(ordered) - 1)
    return ordered[lo] + (ordered[hi] - ordered[lo]) * (pos - lo)


def load(paths):
    files = []
    for path in paths:
        files += sorted(glob.glob(os.path.join(path, "*.json"))) if os.path.isdir(path) else [path]
    runs = defaultdict(list)
    for name in files:
        try:
            with open(name, encoding="utf-8") as handle:
                data = json.load(handle)
        except (OSError, ValueError):
            continue
        if not isinstance(data, dict) or "scenarios" not in data:
            continue
        if "finished" not in data:
            # What a run measured before it failed is not a repeat of the runs that finished.
            print(f"left out {name}: the run did not finish", file=sys.stderr)
            continue
        runs[(data["label"], data["transport"])].append((name, data))
    mixed = False
    for (label, transport), named in runs.items():
        measured = {made_of(data) for _, data in named}
        if len(measured) > 1:
            # One column of two binaries, or of two workloads, would give percentiles that are neither's.
            mixed = True
            print(f"the results labelled {label} ({transport}) are not repeats of one measurement:", file=sys.stderr)
            for name, data in named:
                print(f"  {name}: binary {data.get('sha256')}, {workload(data)}", file=sys.stderr)
    if mixed:
        raise SystemExit("give each binary a --label of its own, and summarize each workload on its own")
    if not runs:
        raise SystemExit("no finished run to summarize in " + " ".join(paths))
    return {column: [data for _, data in named] for column, named in runs.items()}


WORKLOAD = ("size", "live", "streamers", "archived", "dead", "groups", "keys", "startup_seconds", "cpu_seconds", "switches")


def workload(data):
    # A finished run has a result for every scenario it was asked for, and the order they were asked in does not matter.
    return ", ".join([f"{field} {data.get(field)}" for field in WORKLOAD] + ["scenarios " + ",".join(sorted(data["scenarios"]))])


def made_of(data):
    """What two results must share to be repeats of each other: the binary and what it was put through."""
    return (data.get("sha256"), workload(data))


LAT = [("floor_direct", "floor: plain PTY"), ("floor_tmux", "floor: plain tmux attach"), ("keys_quiet", "typing, all quiet"),
       ("keys_bg", "typing, other sessions streaming"), ("keys_self", "typing, focused pane streaming too"),
       ("keys_burst", "fast typing, same load"), ("switch_idle", "switch session, quiet"),
       ("switch_stream", "switch session, streaming"), ("focus_enter", "enter focus"), ("focus_leave", "leave focus")]
CPU = [("idle_list_cpu", "list, all idle"), ("focus_idle_cpu", "focused, all idle"), ("focus_stream_cpu", "focused, streaming"),
       ("list_stream_cpu", "list, streaming")]


def spread(values, digits=1):
    values = [v for v in values if v is not None]
    if not values:
        return "-"
    mid = statistics.median(values)
    if len(values) == 1 or max(values) - min(values) < 10 ** -digits:
        return f"{mid:.{digits}f}"
    return f"{mid:.{digits}f} [{min(values):.{digits}f}-{max(values):.{digits}f}]"


def main():
    args = [a for a in sys.argv[1:] if not a.startswith("--")]
    runs = load(args)
    columns = sorted(runs)
    rows = []
    floors = {}
    for column in columns:
        # A floor whose every key was missed has a count and no median.
        direct = [run["scenarios"].get("floor_direct", {}) for run in runs[column]]
        pooled = [v for floor in direct for v in floor.get("raw", [])]
        medians = [floor["p50"] for floor in direct if "p50" in floor]
        # Pooled samples when every repeat kept them; the median of the runs' medians for results written before they did.
        if pooled and all("raw" in floor for floor in direct):
            floors[column] = f"{pct(pooled, .5):.2f} ms"
        else:
            floors[column] = f"{statistics.median(medians):.2f} ms" if medians else "-"
    for key, title in LAT:
        if not any(key in run["scenarios"] for column in columns for run in runs[column]):
            continue
        for q, label in ((0.5, "p50"), (0.99, "p99")):
            cells = []
            for column in columns:
                raw = [v for run in runs[column] for v in run["scenarios"].get(key, {}).get("raw", [])]
                if raw:
                    cells.append(f"{pct(raw, q):.1f}")
                else:
                    stats = [run["scenarios"][key].get(label) for run in runs[column] if key in run["scenarios"] and run["scenarios"][key].get("n")]
                    cells.append(spread(stats, 2) if stats else "-")
            rows.append((f"{title} {label} (ms)", cells))
        missed = [str(sum(run["scenarios"].get(key, {}).get("missed", 0) for run in runs[column])) for column in columns]
        if any(m != "0" for m in missed):
            # A switch that got no new preview in time is left out of the percentiles; it is not an error, since
            # the cursor crossing a group header or a dead row does it too.
            rows.append((f"{title} timeouts" if key.startswith("switch") else f"{title} missed", missed))
        if key == "keys_bg":
            rows.append(("sessions streaming while typing", [spread([run.get("streamers") for run in runs[column]], 0) for column in columns]))
    for key, title in CPU:
        if not any(key in run["scenarios"] for column in columns for run in runs[column]):
            continue
        for field, label in (("manager", "manager + children"), ("manager_self", "manager only"), ("tmux_server", "agent tmux server"),
                             ("outer_tmux", "outer tmux")):
            cells = [spread([run["scenarios"][key].get(field) for run in runs[column] if key in run["scenarios"]]) for column in columns]
            if any(c != "-" for c in cells):
                rows.append((f"CPU % {title}: {label}", cells))
        cells = [spread([run["scenarios"][key]["bytes_per_s"] / 1024 for run in runs[column] if key in run["scenarios"]]) for column in columns]
        rows.append((f"KiB/s to terminal, {title}", cells))
    for key, title in (("keys_quiet", "typing quiet"), ("keys_self", "typing while streaming")):
        cells = [spread([run["scenarios"][key]["bytes_per_key"] / 1024 for run in runs[column] if key in run["scenarios"]]) for column in columns]
        if any(c != "-" for c in cells):
            rows.append((f"KiB written per key, {title}", cells))
        cells = [spread([run["scenarios"][key]["cpu"].get("manager") for run in runs[column] if key in run["scenarios"]]) for column in columns]
        if any(c != "-" for c in cells):
            rows.append((f"CPU % {title}: manager + children", cells))
    for field, title in (("self_pct_first10", "startup first 10 s: manager only CPU %"), ("children_pct_first10", "startup first 10 s: children CPU %"),
                         ("cpu_s_total", "startup: CPU-seconds in the watch window")):
        cells = [spread([run.get("startup", {}).get(field) for run in runs[column]]) for column in columns]
        if any(c != "-" for c in cells):
            rows.append((title, cells))
    # A run that ended early, or whose server went away, has one reading or none.
    cells = [spread([(run["tmux_server_kb_end"] - run["tmux_server_kb_start"]) / 1024 for run in runs[column]
                     if run.get("tmux_server_kb_end") is not None and run.get("tmux_server_kb_start") is not None]) for column in columns]
    rows.append(("agent tmux server growth over the run (MiB)", cells))
    header = ["metric"] + [f"{label} ({transport}, n={len(runs[(label, transport)])})" for label, transport in columns]
    print("| " + " | ".join(header) + " |")
    print("|" + "|".join([" --- "] + [" ---: "] * len(columns)) + "|")
    for title, cells in rows:
        print("| " + " | ".join([title] + cells) + " |")
    print()
    for column in columns:
        loads = [run["system_before"]["loadavg"][0] for run in runs[column]]
        io = [run["system_before"]["psi_avg10"].get("io") for run in runs[column]]
        print(f"{column[0]} ({column[1]}): load1 at start {loads}, io pressure avg10 {io}, plain-PTY floor p50 {floors[column]}")


if __name__ == "__main__":
    main()
