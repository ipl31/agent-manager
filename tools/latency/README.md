# Input latency and CPU

Measures what a person at the keyboard feels: how long after a key is written
to the terminal the screen shows it, and how much CPU the manager uses while
that happens. It drives a built `agent-manager` through a PTY against sessions
running a fake agent, so the numbers include tmux, the capture path and the
renderer, which a Go benchmark of one function leaves out.

From a checkout on Linux with Go, Git, tmux and Python 3.9+:

```sh
python3 -m unittest discover -s tools/latency -p 'test_*.py'
python3 tools/latency/latency.py                       # builds this checkout, about 7 minutes
python3 tools/latency/summarize.py /tmp/am-latency-checkout-*.json
```

Linux only: CPU and memory come from `/proc`. Nothing here is a CI gate; the
numbers depend on the machine, and only comparisons made on one machine in one
sitting mean anything.

## Files

| File | Purpose |
| --- | --- |
| `latency.py` | The driver. One run of one binary, one JSON result. |
| `fake_agent.py` | Stand-in `codex`: a full-screen TUI that echoes keys into a composer row beside a counter (`#000123#`), streams bursty, colour-heavy output when its mode file says `stream`, and writes the `session_meta` rollout record a real codex writes. No network. |
| `compare.sh <new-results-dir> <direct\|tmux> <repeats> <binary>...` | Runs each binary in turn, `repeats` times over, one at a time, then prints the table. A binary's file name is its column, so each needs its own. Its exit status is non-zero when any run failed, and it prints no table when none finished. Extra `latency.py` flags come from `$LATENCY_FLAGS`; the five the script sets for each run (`--binary`, `--label`, `--transport`, `--seed`, `--out`) are refused there. |
| `summarize.py <results>...` | The table: one column per binary, one row per metric. Latencies pool every sample of every repeat (the floor line too, when every repeat saved its samples); CPU and byte rates are the median of the repeats with the range in brackets. A result whose run did not finish is left out and named. Results under one label that differ in binary, workload, `--startup-seconds`, `--cpu-seconds`, `--switches` or the scenarios measured are refused, not pooled: give each binary a `--label` of its own. No finished run at all is an error, not an empty table. |
| `build-traced.sh <output-binary>` | Builds the checkout with two hooks added through `go build -overlay` (the checkout is not modified): a profile that SIGUSR1 starts and SIGUSR2 stops, written to `$AM_LATENCY_PROFILE_DIR`, and one line per `Update` written to `$AM_LATENCY_TRACE`. Beside each profile `<mode>-<pid>-<NN>.out` the binary leaves two empty files, `.started` once the profiler is on and `.done` once the profile is whole and closed. |
| `trace_summary.py <trace> <result.json> [--keys <window>]` | Which message types built how many frames and how long they took, per window; with `--keys`, what the manager did between a key and its echo, for a typing window the result has: the n-th key is matched to the n-th `KeyMsg` that began after it was written and before its echo was seen, and when keys were written before the previous echo the report says how many, since an Update is then counted once for each key whose interval holds it. Updates are counted in the window they began in; update time is only the part that ran inside it. |
| `tmux_memory.py` | Drives a private tmux server with one kind of request at a time and reports how much memory the server keeps per 1000 of them. A case whose step is larger than one request (a whole attach, capture and detach) is counted by its steps. No manager involved. |

## What a run does

1. Makes a private `HOME`, `AGENT_MANAGER_CONFIG_DIR`, `XDG_*` and
   `TMUX_TMPDIR` in a new `/tmp/aml-*` directory, removes inherited `TMUX`,
   puts the fake `codex` first on `PATH`, and points the HTTP(S) proxy
   variables at a closed port, so the manager's update and feed checks fail
   at once. That is not a network sandbox: a program that ignores the proxy
   variables can still connect. Before anything else it proves that `tmux -L`
   resolves under the private `TMUX_TMPDIR`. Every other tmux command the
   harness issues uses `-S <absolute private socket>`, with one exception:
   before and after the run it lists the sessions on your own `agentmgr`
   socket, read-only, to show the run left them alone. Afterwards
   every server on a private socket is stopped, and the directory is removed
   unless `--keep` is given. A server that cannot be seen to stop keeps the
   directory and fails the run, whose result is then written without
   `finished`.
2. Builds a workspace through the real CLI: 18 groups and 12 live sessions
   (`agent-manager spawn --tool codex`) in 4 small Git repositories with
   uncommitted changes. Then 10 dead and 620 archived rows are cloned from a
   spawned row by SQL, because a profile that has been used for months holds
   hundreds of archived rows and some costs grow with them.
3. Starts the TUI on a 378x70 PTY. `--transport direct`: the manager owns the
   PTY. `--transport tmux`: a tmux client owns the PTY and the manager runs in
   its pane, as it does for someone who starts it inside tmux.
4. Runs the windows below in order (choose with `--scenarios`). A manager that
   exits while a window is being measured fails the run, and so does a kill
   of the driver, which still takes the private servers down; a second kill
   during the takedown does not cut it short. A scenario name
   the driver does not know is refused before anything starts, as are
   `--live 0`, a `--cpu-seconds` that is not a finite number above 0 and a
   `--startup-seconds` that is not a finite number of 0 or more.

| Window | Result keys | What it measures |
| --- | --- | --- |
| `floor` | `floor_direct`, `floor_tmux` | Key-to-echo of the fake agent alone on a PTY, and inside a plain `tmux attach`. Both keep `raw`, like the other typing windows. |
| (always) | `startup` | The manager's own CPU and its forked children's from the moment it is launched, sampled about once a second until `--startup-seconds` after launch. CPU it used before the driver could first read it is counted, in both transports. |
| `idle` | `idle_list_cpu` | CPU on the list with every session idle. |
| `switch` | `switch_idle` | `j`/`k` on the list until another session's pane is on screen. |
| `focus` | `focus_enter`, `focus_leave` | Enter until the focused frame shows; ctrl+q until the list legend shows. |
| `keys_quiet` | `keys_quiet`, `focus_idle_cpu` | Key-to-echo while focused with everything quiet, then CPU focused and idle. |
| `keys_bg` | `keys_bg` | Key-to-echo while `--streamers` other sessions stream: 4, or every other session when `--live` is under 5. A number below 0 or above `--live` minus one is refused. |
| `keys_self` | `keys_self` | The same with the focused session streaming too. |
| `keys_burst` | `keys_burst` | The same, keys 30 to 60 ms apart. |
| `cpu_stream` | `focus_stream_cpu` | CPU focused on a streaming session. |
| `switch_bg` | `switch_stream`, `list_stream_cpu` | Switching and CPU on the list while sessions stream. |

## What the numbers mean

- **Key-to-echo**: one byte is written to the PTY master; the clock stops when
  the first chunk whose counter has reached that byte is read back. That is
  the byte's own counter, or a later one when two keys land between two
  frames. Keys are sent 90 to 260 ms apart, uniformly random, so they land on
  every phase of the manager's timers, and each is sent on time whether or
  not the one before it has been echoed: every binary is typed at on the same
  schedule. An SSH hop and the terminal's own drawing come on top, equally
  for every binary and for the floor.
- Each window draws its key gaps and pauses from its own generator, made from
  `--seed` and the window's name, so a window's schedule is the same in every
  run of that seed whatever the windows before it did.
- **Added latency** is key-to-echo minus the `floor_direct` median.
- **CPU** is `utime+stime` from `/proc/<pid>/stat`, as a percentage of one
  core. `manager` includes the children it reaped (every tmux, ps and git it
  forks), `manager_self` leaves them out, `tmux_server` is the private agent
  server (it also parses the fake agents' output), and `outer_tmux` is the
  client-side server in the tmux transport.
- **bytes_per_key** and **bytes_per_s** are what the manager writes to the
  terminal, the second over the time the window really took.
- **missed** counts keys or switches whose effect never showed within the
  timeout. For switches a miss is expected at each end of the block of live
  rows: the cursor lands on a group header or a dead row and the harness turns
  round. A key is given up on 3 s after it was sent and a switch after 0.8 s;
  the keys after a missed one are still sent on time. The key that turns a
  switch round is timed to the pane it left coming back. The table shows a
  switch scenario's count as a `timeouts` row, and how many sessions streamed
  while typing as a row of its own.
- **tmux_server_kb_start/end** is `VmRSS+VmSwap` of the private agent server.

## Comparing two builds

```sh
go build -o /tmp/am-main .                 # on main
go build -o /tmp/am-change .               # on the branch
LATENCY_FLAGS="--scenarios idle,switch,keys_quiet,keys_bg --keys 100 --switches 20 --startup-seconds 20 --cpu-seconds 12" \
  tools/latency/compare.sh /tmp/am-compare direct 2 /tmp/am-main /tmp/am-change
```

About 3 minutes a run with those flags. Run one measurement at a time, with no
build or test running beside it, and compare binaries only from runs
interleaved in one `compare.sh`.

## Finding where the time goes

```sh
tools/latency/build-traced.sh /tmp/am-traced

# which messages build frames, and what happens between a key and its echo
AM_LATENCY_TRACE=/tmp/am-trace.txt python3 tools/latency/latency.py --binary /tmp/am-traced \
  --scenarios keys_quiet --keys 60 --startup-seconds 20 --out /tmp/am-traced.json
python3 tools/latency/trace_summary.py /tmp/am-trace.txt /tmp/am-traced.json --keys keys_quiet

# one CPU profile per window: cpu-<manager pid>-01.out, -02.out, ... in window order
mkdir /tmp/am-profiles
AM_LATENCY_PROFILE_DIR=/tmp/am-profiles python3 tools/latency/latency.py --binary /tmp/am-traced \
  --signal-profile --scenarios idle,keys_quiet --out /tmp/am-profiled.json
go tool pprof -top -cum /tmp/am-traced /tmp/am-profiles/cpu-*-02.out
```

A traced binary carries instrumentation; quote numbers from an ordinary one.
It stops at once, with the reason, when it cannot write the trace or a
profile it was asked for. `--signal-profile` needs `AM_LATENCY_PROFILE_DIR`
and a traced binary. The driver starts a window only when that window's
`.started` file is there and goes on only when its `.done` file is; a run
stops if the first does not come within 5 s (an ordinary binary) or the
second within 30 s.

A trace file is appended to, so several runs can share one: each line ends
with the process id of the manager that wrote it, and `trace_summary.py`
takes the lines of the manager the result names (`pids.manager`) that fall
inside the result's windows. A profile is named for that process id too and
is never written over: a run that would write over one stops instead. The
result's `hooks` holds the trace and profile paths the run was given.

## Limits

- The fake agent is not a real CLI: it does not reproduce one's redraw
  pattern, hooks or MCP traffic.
- Latency is measured at the PTY master on the machine itself; the network and
  the terminal emulator are not in the loop.
- The driver waits for text the manager draws (`focused ·` in the focused
  footer, `quick prompt mode` in the list legend). If either changes, the
  focus windows come back with fewer samples than the eight asked for, or
  none, and the driver needs the new text.
- If the fake agent's counter runs ahead of the keys the driver sent,
  something else is typing into the focused session and the run stops.
- Results from before keys were sent on a fixed schedule are not comparable
  with later ones; the table refuses to pool the two.
- `build-traced.sh` renames `Model.Update` and `Model.prepareFrame` by their
  declaration lines and stops with a message if either has moved.
