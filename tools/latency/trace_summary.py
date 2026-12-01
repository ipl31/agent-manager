#!/usr/bin/env python3
"""Where a traced binary spent its Updates, against the windows of a latency.py result.

The trace is what a build-traced.sh binary writes to $AM_LATENCY_TRACE: one
line per Update. For each measured window this prints how many updates and
frames there were and which message types they came from; with --keys, also a
timeline of what the manager did between a key being written and its echo.

usage: trace_summary.py <trace file> <result.json> [--keys <window>]
"""
import argparse
import collections
import json
import statistics


def pct(values, q):
    ordered = sorted(values)
    return ordered[min(len(ordered) - 1, int(len(ordered) * q))] if ordered else 0


def read_trace(path, pid=None):
    """Rows of (monotonic ns, message type, update ns, frames built, frame ns, frame changed).

    A trace is appended to, so one file may hold the lines of several
    managers. With pid, only that manager's are kept.
    """
    rows = []
    with open(path, encoding="utf-8") as trace:
        for line in trace:
            parts = line.split()
            if len(parts) != 7 or (pid is not None and int(parts[6]) != pid):
                continue
            rows.append((int(parts[0]), parts[1].split(".")[-1], int(parts[2]), int(parts[3]), int(parts[4]), parts[5] == "true"))
    return rows


def window_report(rows, name, begun, ended):
    inside = [row for row in rows if begun <= row[0] < ended]
    seconds = (ended - begun) / 1e9
    started = collections.defaultdict(list)
    for row in inside:
        started[row[1]].append(row)

    # Counts are of what began in the window; time is only the part of each Update that ran inside it.
    def overlap(row):
        return max(0, min(row[0] + row[2], ended) - max(row[0], begun))

    running = [row for row in rows if row[0] < ended and row[0] + row[2] > begun]
    busy: dict[str, int] = collections.defaultdict(int)
    for row in running:
        busy[row[1]] += overlap(row)
    update_ms = sum(overlap(row) for row in running) / 1e6
    frames = sum(row[3] for row in inside)
    frame_ms = [row[4] / 1e6 for row in inside if row[3]]
    built = f"frame p50 {pct(frame_ms, .5):.1f} p90 {pct(frame_ms, .9):.1f} max {max(frame_ms):.1f} ms" if frame_ms else "no frame built"
    lines = [f"== {name}: {seconds:.1f}s, {len(inside)} updates ({len(inside) / seconds:.1f}/s), {frames} frames built "
             f"({frames / seconds:.1f}/s), update time {update_ms:.0f} ms = {update_ms / 10 / seconds:.1f}% of wall; {built}",
             f"   {'message':42s} {'n':>5s} {'n/s':>6s} {'ms tot':>8s} {'ms avg':>7s} {'frames':>6s} {'changed':>7s}"]
    for kind, total in sorted(busy.items(), key=lambda pair: -pair[1])[:14]:
        items = started[kind]
        average = sum(row[2] for row in items) / len(items) / 1e6 if items else 0.0
        lines.append(f"   {kind:42s} {len(items):5d} {len(items) / seconds:6.1f} {total / 1e6:8.0f} {average:7.2f} "
                     f"{sum(row[3] for row in items):6d} {sum(1 for row in items if row[5]):7d}")
    return lines


def key_report(rows, window, sent, shown=6):
    lines = [f"== per-key timeline for {window} (first {shown} of {len(sent)}), ms after the key was written to the PTY"]
    spans = collections.defaultdict(list)
    overlapping = sum(1 for index in range(1, len(sent)) if sent[index][0] < sent[index - 1][1])
    if overlapping:
        lines.append(f"   {overlapping} of {len(sent)} keys were written before the previous key's echo was seen: key_to_update_ms is matched "
                     "key by key, but frames, FrameMsg_count and update_busy_ms count an Update once for each key whose interval holds it")
    key_messages = sorted(row for row in rows if row[1] == "KeyMsg")
    taken = 0
    for index, (start, seen) in enumerate(sent):
        inside = [row for row in rows if start - 2_000_000 <= row[0] <= seen + 1_000_000]
        if index < shown:
            lines.append(f" key {index}: echo seen at +{(seen - start) / 1e6:.1f} ms")
            lines.extend(f"    +{(row[0] - start) / 1e6:7.2f} ms  {row[1]:34s} update {row[2] / 1e6:6.2f} ms  "
                         f"frames {row[3]} ({row[4] / 1e6:.2f} ms) changed={row[5]}" for row in inside)
        # Every Update that overlaps the key's interval counts as busy, one that
        # began well before the key was written included; the timeline above
        # lists only those that began near it.
        busy = sum(min(row[0] + row[2], seen) - max(row[0], start) for row in rows if row[0] + row[2] > start and row[0] < seen)
        spans["update_busy_ms"].append(busy / 1e6)
        # The figures count what began between the key and its echo; the timeline's margins are for reading only.
        during = [row for row in rows if start <= row[0] < seen]
        spans["frames"].append(sum(row[3] for row in during))
        spans["total_ms"].append((seen - start) / 1e6)
        # Keys are written and handled in order, so this key's message is the first one not already some earlier key's.
        # One that began only after the echo was seen is not this key's.
        own = next((position for position in range(taken, len(key_messages)) if key_messages[position][0] >= start - 500_000), None)
        if own is not None and key_messages[own][0] < seen:
            spans["key_to_update_ms"].append((key_messages[own][0] - start) / 1e6)
            taken = own + 1
        frame_messages = [row for row in during if row[1] == "FrameMsg"]
        spans["FrameMsg_count"].append(len(frame_messages))
        if frame_messages:
            spans["send_to_first_FrameMsg_ms"].append((frame_messages[0][0] - start) / 1e6)
        ended = [row for row in frame_messages if row[0] + row[2] <= seen]
        if ended:
            spans["last_FrameMsg_end_to_echo_ms"].append((seen - (ended[-1][0] + ended[-1][2])) / 1e6)
    for name, values in spans.items():
        lines.append(f"   {name:32s} p50 {statistics.median(values):7.2f}  p90 {pct(values, .9):7.2f}  max {max(values):7.2f}")
    return lines


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("trace")
    parser.add_argument("result")
    parser.add_argument("--keys", metavar="WINDOW", help="a typing window of the result, such as keys_quiet")
    args = parser.parse_args()
    with open(args.result, encoding="utf-8") as handle:
        result = json.load(handle)
    if "pids" not in result:
        raise SystemExit(f"{args.result} is from a run that ended before its manager started, so no line of the trace is its own")
    rows = read_trace(args.trace, result["pids"]["manager"])
    for name, begun, ended in result.get("marks", []):
        print()
        print("\n".join(window_report(rows, name, begun, ended)))
    if args.keys:
        typing = sorted(name for name, scenario in result["scenarios"].items() if "sent" in scenario)
        if args.keys not in typing:
            raise SystemExit(f"{args.result} has no typing window {args.keys}; its typing windows are: {', '.join(typing) or 'none'}")
        print()
        print("\n".join(key_report(rows, args.keys, result["scenarios"][args.keys]["sent"])))


if __name__ == "__main__":
    main()
