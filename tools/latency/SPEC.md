# Latency harness: functional specification

This document says what the latency harness in this directory does, precisely
enough that someone who has never seen its source can build another one and
get the same measurements from the same binary on the same machine. It
describes behaviour, data and timing. It contains no code and prescribes no
language, file layout or internal structure. Section 16 says what "the same
measurements" means and how to check it.

Words in capitals (MUST, MUST NOT, SHOULD, MAY) are requirements on a
reimplementation. Everything stated as a number is part of the workload or of
a measurement's definition unless it is marked as a tolerance or a default.

## 1. Purpose and scope

The harness answers one question about a built `agent-manager` binary: how
long after a key is written to the terminal does the screen show it, and how
much CPU does the manager use while that happens. It does so by running the
real binary on a pseudo-terminal against sessions that run a stand-in agent,
so the numbers include tmux, the manager's capture path and its renderer.

It consists of seven functions:

1. A **stand-in agent** that the manager launches in place of a real CLI.
2. A **driver** that performs one run of one binary and writes one result.
3. A **comparison runner** that interleaves runs of several binaries.
4. A **table** that turns results into one column per binary.
5. A **traced build** of the manager that records one line per update and can
   take a profile per measured window.
6. A **trace report** that reads those lines against a result.
7. A **tmux memory probe**, independent of the manager.

Out of scope: any platform but Linux (CPU and memory come from `/proc`), any
network or terminal-emulator latency, and use as a pass/fail gate. Numbers
depend on the machine; only comparisons made on one machine in one sitting
mean anything.

## 2. What the harness needs from its surroundings

### 2.1 The machine

Linux with `/proc`, tmux, Git, a POSIX shell, `ps`, and a Go toolchain when a
binary has to be built. Pressure-stall files under `/proc/pressure` are read
when present and skipped when not.

### 2.2 The program under test

The harness depends on the following behaviour of `agent-manager`. If any of
it changes, the harness has to change with it; a reimplementation MUST fail
with a clear message, not measure something else, when one of these does not
hold.

Command line, each run with the private environment of section 4:

- `--version` prints a version line.
- `sessions --json` succeeds and creates the state database as a side effect.
- `create-group <name> --directory <dir> --json` creates a group.
- `spawn --tool codex --name <name> --group <group> --directory <dir> --json`
  starts a session and prints a JSON object whose `id` is the session id,
  eight lowercase hexadecimal characters.

State: a SQLite database `state.db` in the directory named by
`AGENT_MANAGER_CONFIG_DIR`, with

- a `settings` table of `key` and `value`, in which `last_seen_version` and
  `pane_size` (written as `<columns>x<rows>`) are honoured;
- a `sessions` table whose rows include `id`, `name`, `status`, `archived`,
  `group_name`, `created_at`, `last_status_at`, `agent_session_id` and
  `sort_order`.

Processes: the manager keeps its sessions on a tmux server whose socket is
`agentmgr` in the directory `tmux-<uid>` under `TMUX_TMPDIR`. It starts the
tool named `codex` found first on `PATH`, and gives that process its session
id in the environment variable `AGENT_MANAGER_SESSION_ID`.

Interface: with no arguments the manager runs a full-screen interface in
which

- the list shows a preview of the session under the cursor, so that what the
  agent in that session has drawn reaches the terminal;
- `j` and `k` move the cursor down and up;
- Enter focuses the session under the cursor, after which keys go to its
  agent, and the footer then contains the text `focused ·` (the last
  character is U+00B7);
- Control-Q (byte 0x11) leaves focus, after which the list legend contains
  the text `quick prompt mode`;
- `q` on the list quits.

The traced build (section 12) additionally depends on two declarations in the
manager's source being where the build expects them.

## 3. Clock and statistics

**Clock.** Every timestamp the harness records is a reading of the kernel's
monotonic clock (`CLOCK_MONOTONIC`) in nanoseconds. The traced build stamps
its lines with the same clock, which is what lets a trace be laid over a
result.

**When output "is seen".** The driver reads the terminal in chunks. The time
a chunk is seen is one clock reading taken immediately after the read that
returned it. Everything in a chunk has that one time. All output latencies
end at such a time.

**Percentiles in results and in the table.** Sort the samples. For a
quantile q, the position is (n − 1) × q; the value is the linear
interpolation between the samples at the floor of that position and the next
one. One sample is its own every percentile. No samples has no percentile.

**Summary of a set of latencies.** The count `n` and, when n is above zero,
`p50`, `p90`, `p99`, `max`, `min` and `mean`, each rounded to two decimal
places, in milliseconds.

**CPU.** CPU time of a process is its user plus system time from
`/proc/<pid>/stat`, converted with the system's clock-tick rate. A process's
own time and the time of the children it has waited for are both taken from
one read of that file, never from two reads. A percentage is CPU seconds
divided by elapsed wall seconds, times 100: a percentage of one core. A
process that no longer exists has no reading, which is recorded as null and
never as zero.

**Memory.** Resident plus swapped memory of a process, `VmRSS` plus `VmSwap`
from `/proc/<pid>/status`, in kB; null for a process that is gone.

## 4. The private environment

Each run happens in a world of its own and MUST NOT read or change the
caller's own manager state or tmux servers.

### 4.1 Layout

A new directory directly under `/tmp` whose path is short: tmux refuses a
socket path over roughly a hundred bytes and silently uses the user's default
socket instead. If the manager's socket path in it would be longer than 95
characters the run is refused before anything starts.

Inside it: a home directory, a manager configuration directory, a tmux
temporary directory containing `tmux-<uid>` with mode 0700, a directory of
executables, a control directory for the stand-in agent's mode files, and a
working directory for repositories.

### 4.2 Environment given to every process of the run

Only these variables, nothing inherited beyond them:

| Variable | Value |
| --- | --- |
| `PATH` | the private executables directory first, then the directories in which tmux, git, python3, ps and sh were found, then `/usr/bin` and `/bin` |
| `HOME` | the private home |
| `XDG_CONFIG_HOME`, `XDG_CACHE_HOME`, `XDG_DATA_HOME`, `XDG_STATE_HOME` | `.config`, `.cache`, `.local/share`, `.local/state` under the private home |
| `AGENT_MANAGER_CONFIG_DIR` | the private configuration directory |
| `TMUX_TMPDIR` | the private tmux temporary directory |
| `TERM` | `xterm-256color` |
| `LANG` | `en_US.UTF-8` |
| `SHELL` | `/bin/sh` |
| `USER`, `LOGNAME` | the caller's user name |
| `HTTPS_PROXY`, `HTTP_PROXY`, `https_proxy`, `http_proxy` | `http://127.0.0.1:1` |
| `GIT_CONFIG_GLOBAL` | a file in the private home that sets a user name, an e-mail address and `main` as the default branch |
| `GIT_CONFIG_NOSYSTEM` | `1` |

`TMUX` is absent, so nothing resolves to the tmux server the caller may be
sitting in. The proxy variables make the manager's update and feed checks
fail at once; they are not a network sandbox. The three variables of the
traced build (section 12) are passed through when the caller set them, with
relative paths made absolute first, because the manager starts in another
directory.

Any tool the run needs and cannot find on the caller's `PATH` refuses the run
by name.

### 4.3 The stand-in on PATH

The private executables directory holds one executable named `codex`, which
runs the stand-in agent with the arguments it was given, the private home as
the place to write its rollout record, and the control directory. Paths in it
MUST survive spaces and quotes in the checkout's path.

### 4.4 Proof of isolation

Before anything real starts, the driver starts a throwaway tmux session by
socket name (not path) and checks that its socket appeared under the private
`tmux-<uid>` directory. If it did not, the run is refused. That probe is the
one tmux command addressed by name; every other tmux command the harness
issues names its socket by absolute path inside the private directory.

One exception reads outside the private world: before and after the run the
driver lists the sessions on the caller's own `agentmgr` socket, read-only,
with a five-second limit, and warns if the list changed. A server that does
not answer in time yields a warning that the comparison could not be made.
Neither outcome fails the run.

### 4.5 Taking it down

At the end of a run, however it ends:

1. Every socket in the private `tmux-<uid>` directory is a server this run
   started. Each is told to stop. A stop that is accepted counts as stopped;
   one that is refused is checked by asking the same socket for its sessions,
   and counts as stopped only if nothing answers. Each call has a
   twenty-second limit. One server that will not stop does not prevent the
   others from being stopped.
2. If every server stopped, the private directory is removed, unless the
   caller asked to keep it. If one did not, the directory stays (its socket
   is the only way left to reach that server), a warning names it, and the
   run fails.
3. Keeping the directory never keeps servers: they are stopped either way.

A setup that is refused, fails or is interrupted part way takes itself down
the same way.

## 5. The stand-in agent

A program that looks to the manager like the `codex` CLI. Its drawing is part
of the workload: the volume and shape of what it writes decide how much the
manager and tmux have to do. A reimplementation MUST reproduce the layout,
the counter, the marker, the control file and the stream's rhythm; it need
not reproduce the same pseudo-random words.

### 5.1 Before the screen

- Asked for its version (`--version` or `-V`), it prints `codex-cli 0.172.0`
  and exits successfully.
- Started with a first argument of `app-server`, `mcp`, `login`, `exec` or
  `completion`, it exits with failure at once.
- Started without a terminal on standard input, it exits with failure.
- Otherwise, when it was given a home, it first writes the record a real
  codex leaves: a file
  `.codex/sessions/<YYYY>/<MM>/<DD>/rollout-<timestamp>-<uuid>.jsonl` (UTC)
  holding one JSON line of type `session_meta` whose payload carries a
  session id, the working directory, originator `codex-tui` and CLI version
  `0.172.0`. This lets the manager bind a conversation and stop looking for
  one.

### 5.2 Identity and control

Its identity is the manager's session id from `AGENT_MANAGER_SESSION_ID`, or
an identity given for runs without a manager, or `default`.

Its mode is `idle` or `stream`, read from the file `<identity>.mode` in the
control directory. It looks at the file every 0.1 s and re-reads it only when
its modification time changed. An empty file means idle. A file that cannot
be read is tried again next time. The driver changes a mode by writing a
temporary file and renaming it over the mode file, so the agent never reads
half a word.

### 5.3 Screen

It uses the alternate screen, puts the terminal in raw mode, and restores
both on exit. Minimum size 40 columns by 12 rows; with R rows:

| Row | Content |
| --- | --- |
| 1 | a bold title, then, dim, the marker `PANE=<identity>=` |
| 2 to R−5 | the transcript, a scroll region |
| R−4 | the status line |
| R−2 | the composer |
| R | a dim footer line |

It redraws everything on a window-size change. At start the transcript gets
six lines.

**The composer** shows a prompt mark, the last characters typed (at most 40,
fewer in a narrow pane so that the counter stays on the row), and directly
after them the counter `#NNNNNN#`: the number of input bytes received so far
as six decimal digits between two hash marks. Before any input it shows a dim
placeholder and no counter. The cursor is left after the counter.

**Input.** Every input byte adds one to the counter, whatever the byte.
Printable bytes are appended to the typed text; backspace and delete remove
its last character; a line end moves the typed text into the transcript and
clears it; Control-C ends the program. After each read of input the composer
is drawn once. So several bytes that arrive in one read produce one drawing,
showing the last of their counters; the counters in between are never drawn.
This matters to section 7.

**Transcript lines** are drawn by scrolling the region one row and writing
the new last row. A line is one of three kinds, chosen at random:

- 55%: a bullet and a run of common words (between 8 and about a seventh of
  the width), of which about 12% are bold, 10% in a random 24-bit colour and
  8% in cyan between backticks;
- 25%: a diff-like line, a dim line number then a `+` or `−` line of 4 to 14
  words on a green or red 256-colour background;
- 20%: a short grey continuation line of 3 to 10 words.

The random choices are seeded from the identity, so one session draws the
same sequence in every run.

### 5.4 Streaming

In stream mode, every 50 to 120 ms (uniform) it takes a tick. Ticks alternate
between bursts lasting 0.3 to 1.2 s and pauses of 0.1 to 0.6 s after each
burst. In a tick inside a burst it writes one to three transcript lines.
Every tick redraws the status line, which shows a two-state spinner whose
colour cycles through six values, the word Working, and the seconds elapsed.
Leaving stream mode writes a blank transcript line and a dim line saying how
long it worked. In idle mode it writes nothing unless typed at.

## 6. Terminal handling in the driver

The driver runs a program on a pseudo-terminal of a given size, as a session
leader with that terminal as its controlling terminal, and holds the other
end.

- **Reading.** Non-blocking, in chunks of up to 64 KiB, each stamped as in
  section 3. A running total of bytes read is kept. The most recent output is
  retained for searching, at least the last 2 MiB; positions in it are
  absolute byte offsets from the start of the run, so "output since this
  moment" stays meaningful when old output is discarded.
- **Waiting for text.** Wait until given text, or a match of a pattern that
  satisfies a condition, appears at or after a given offset, up to a time
  limit. The time of the match is the time of the most recently read chunk.
- **Settling.** Read until nothing arrives for a quiet period, up to a limit.
- **Exit while measuring.** End of output from the program, before the driver
  itself began closing it, fails the run. It is never treated as a quiet
  interval.
- **Recording.** Optionally every byte read is also written to a file. The
  file is opened before the program starts, so a recording that cannot be
  opened starts nothing.
- **Terminal queries.** When the manager owns the terminal directly, the
  driver answers the queries a terminal emulator would answer, each exactly
  once, including when a query is split across two reads:

  | Query | Reply |
  | --- | --- |
  | primary device attributes | VT220 with ANSI colour (`62;22`) |
  | foreground colour (OSC 10) | `rgb:c6c6/cccc/d6d6` |
  | background colour (OSC 11) | `rgb:0f0f/1111/1515` |
  | cursor position | row 1, column 1 |

  In the tmux transport tmux answers these itself and the driver stays
  silent.
- **Closing.** Ask the program to terminate, wait five seconds, then kill it.

### 6.1 Finding the counter and the marker in the stream

The counter is not always a contiguous run of bytes. A tmux client that is
busy draws a row a few cells at a time and re-sends colour and
character-set sequences where it resumes. The driver MUST therefore find a
counter whose hash marks and six digits are separated by any number of
colour/attribute sequences or character-set selections, and nothing else.

The marker is `PANE=`, eight lowercase hexadecimal characters, `=`.

## 7. Measuring typing

This is the core of the harness. A typing window sends N single keys (the
letter `x`) to a program that shows a counter, and measures for each key the
time from writing it to seeing a frame that reflects it.

### 7.1 Schedule

The schedule is the workload and MUST NOT depend on how the program responds.

- Each key has a planned time. The first is one gap after the window starts;
  each next one is one gap after the *planned* time of the one before, not
  after the time it was actually sent. A key is sent as soon as its planned
  time has passed. A driver that was delayed sends the overdue keys at once
  and is then back on plan.
- A key is sent whether or not earlier keys have been echoed. A slow program
  is typed at exactly as a fast one is, and has several keys in flight.
- A gap is uniformly random: 90 to 260 ms in ordinary typing, 30 to 60 ms in
  fast typing.

### 7.2 Random numbers

Each window draws from its own generator, determined by the run's seed and
the window's result name (section 9). A window's gaps are therefore the same
in every run with that seed, whatever happened in earlier windows, including
how many presses an earlier window needed. Two binaries compared with one
seed receive identical schedules. A reimplementation need not reproduce the
original's exact sequence of numbers, only this property and the
distributions.

### 7.3 Timing a key

The driver knows the counter value each key will produce: the counter before
the window plus the key's position.

- A key's latency runs from a clock reading taken immediately before the key
  is written to the time (section 3) of the first chunk, read after the
  window began, whose *last* counter is at least that key's value.
- Because the agent draws once per read of input, two keys that reach it
  together produce one frame showing the later counter. That frame is the
  only one the earlier key gets, so it stops the clock for both. The counter
  only increases, so a frame showing a later key's counter always reflects
  every earlier key.
- A chunk with no counter in it changes nothing.

### 7.4 Missed keys

A key is given up on 3 s after it was sent. A frame that reflects it but is
first read at or after that moment is a miss too, not a latency above three
seconds. A missed key has no latency and adds one to the window's `missed`
count. Missing a key does not delay any other key. One read may time a newer
key and miss an older one.

### 7.5 A counter that is ahead

If a chunk shows a counter greater than the number of keys sent so far,
something else is typing into the session. The run fails: with the rule of
7.3 every later frame would look like an early echo.

### 7.6 What a typing window records

The latency summary, `missed`, every latency as `raw` (rounded to two
decimals, in send order), and `sent`: for each timed key its send time and
seen time on the monotonic clock. Windows on the manager also record CPU over
the window for each process of section 8.3 and `bytes_per_key`, the bytes the
terminal received during the window divided by N.

## 8. Other measurements

### 8.1 Switching sessions

Presses `j` or `k` on the list until a wanted number of presses have each
brought another session's preview on screen.

- Before each press the driver reads output for a pause drawn uniformly from
  0.35 to 0.7 s.
- A press's latency runs from just before the key is written to the chunk
  that completes a marker for a session other than the one shown before.
- If no such marker comes within 0.8 s the cursor has left the live rows (a
  group header or a dead row): the press is counted in `missed`, the
  direction is reversed (counted in `flips`) and the pane on screen is
  unknown.
- The first press after a reversal is timed only to the marker of the pane
  that was left. A late preview of the abandoned row may still arrive and is
  not that press's. After two timeouts in a row the pane waited for is still
  the one originally left.
- The window starts with `j` and gives up after four times the wanted number
  of presses.

It records the latency summary, `raw`, `missed` and `flips`. A miss here is
normal and is not an error.

### 8.2 Entering and leaving focus

Eight rounds. In each: read for 0.5 to 0.9 s, press Enter and time it to the
chunk that completes the focused-footer text; read for 0.5 to 0.9 s, press
Control-Q and time it to the chunk that completes the list-legend text. Each
wait is limited to 3 s; a wait that runs out contributes no sample. Each
direction records its summary and `raw`.

### 8.3 CPU and bytes over a window

For a window of a given length the driver reads output for that long and
records, as percentages of one core over the time that really elapsed:

- `manager`: the manager and the children it reaped (every tmux, ps and git
  it forked);
- `manager_self`: the manager alone;
- `tmux_server`: the private agent server, which also parses what the agents
  draw;
- `outer_tmux`: the client-side tmux server, in the tmux transport only;

and `bytes_per_s`, the bytes the terminal received over that same elapsed
time. A process that went away during the window has null.

### 8.4 Startup

The driver reads the clock immediately before launching the manager. From
then until the startup duration has elapsed it reads output and samples the
manager's own and children's CPU about once a second, the last wait shortened
so the watch ends on time. The baseline is zero CPU at launch, so work done
before the driver first learned the process id is counted, in both
transports. A manager that disappears during the watch fails the run.

Recorded: the watch length; own and children's CPU percentages for the first
ten seconds, for seconds ten to thirty and for the rest, each computed from
the two samples nearest those edges over the time actually between them (null
when the watch did not reach that far); total CPU-seconds over the watch; and
the per-interval series with the sample times. A duration of zero skips the
watch.

### 8.5 The floors

What the terminal path costs with no manager in it, for subtraction:

- `floor_direct`: the stand-in agent alone on a terminal of the pane's size,
  typed at as in section 7 with ordinary gaps;
- `floor_tmux`: the same agent in a session on a private tmux server, reached
  through a plain tmux attach on a terminal one row taller.

Each is allowed to settle first (quiet for 0.5 s, at most 10 s). Each records
the summary, `missed` and `raw`.

## 9. One run

### 9.1 Arguments

| Argument | Default | Meaning |
| --- | --- | --- |
| binary | build the checkout | the program under test |
| label | the binary's file name, or `checkout` when built | its column in the table |
| transport | direct | `direct`: the manager owns the terminal. `tmux`: a tmux client owns it and the manager runs in its pane |
| columns, rows | 378, 70 | terminal size |
| live sessions | 12 | sessions really running |
| streamers | 4, or every other session when fewer than 5 are live | other sessions that stream |
| groups | 18 | |
| dead rows | 10 | |
| archived rows | 620 | |
| keys | 150 | per typing window |
| switches | 40 | per switch window |
| CPU seconds | 20 | per CPU window |
| startup seconds | 45 | |
| scenarios | all | which windows to run |
| output | a new file in the system temporary directory | result file |
| keep | off | leave the private directory in place |
| record | off | save the terminal stream beside the result |
| seed | 1 | |
| signal profile | off | take a profile per window from a traced build |

Refused before anything starts, each with a message naming the argument:
groups below 1; live below 1; streamers below 0 or above live minus one; CPU
seconds not finite or not above 0; startup seconds not finite or below 0; a
scenario name that does not exist; recording when the result's name would
collide with the recording's; signal profile with no profile directory, or
with no scenario that has a window to profile; any platform but Linux.

### 9.2 Sequence

The order, the pauses and the waits below are part of the measurement.

1. **Record the context**: label, the binary's path and the first sixteen
   hexadecimal characters of its SHA-256, every workload and measurement
   setting, the start time, load averages and pressure figures.
2. **Build the private environment** (section 4) and record the manager's
   version line.
3. **Floors**, if asked (section 8.5). The pane size used here and below is
   the terminal's columns minus 124, at least 80, by its rows minus 9.
4. **Build the workspace** through the real command line:
   - four Git repositories, each with three commits of a 50-line file apiece
     and then one uncommitted change of 60 lines;
   - the groups, named in order, each on one of the repositories in rotation;
   - settings: `last_seen_version` far in the future, so no release notes
     open, and `pane_size` set to the pane size above;
   - the live sessions, spawned with the `codex` tool, named in order, each
     in a repository in rotation; the first six in the first group and the
     rest going round the next five groups (all in the one group when there
     is only one); each set to idle;
   - a check that the manager's tmux server is on the private socket, failing
     the run otherwise;
   - the dead and archived rows, written directly into the database as copies
     of the first live session's row with a new id, a name, status dead, the
     archived flag for the archived ones, groups in rotation, creation and
     status times before the original's and descending, no agent session id,
     and sort orders after the live ones. These exist because a profile used
     for months holds hundreds of archived rows and some costs grow with
     them.
5. **Wait 2 s.**
6. **Launch the manager** and note the launch time.
   - Direct: on a terminal of the full size, answering terminal queries.
   - tmux: in a detached session one row shorter on a second private server,
     then a plain tmux attach to it on a terminal of the full size. The
     manager's process id is that pane's.
7. Record the process ids of the manager, the agent tmux server and the outer
   tmux server.
8. **Startup watch** (section 8.4), then settle (quiet 1.5 s, at most 40 s).
   Record the bytes received so far and the agent server's memory.
9. **`idle`**: a CPU window on the list, result `idle_list_cpu`.
10. **Land on a live session**: press `j`, up to 40 times, waiting up to 1 s
    each for any marker. Settle (quiet 1 s, at most 10 s).
11. **`switch`**: a switch window, result `switch_idle`. If it ended on an
    unknown pane, land on a live session again.
12. The session now on screen is the focused session; record its id. Settle
    as in step 10. If any later scenario was asked for and no session is on
    screen, fail the run.
13. **`focus`**: the rounds of section 8.2, results `focus_enter` and
    `focus_leave`.
14. **Enter focus for typing**: read for 0.8 s, press Enter, settle. Send one
    key and wait up to 5 s for a counter; no counter fails the run. That
    counter is the starting value for the typing windows. Settle (quiet
    0.6 s, at most 5 s).
15. **`keys_quiet`**: a typing window with ordinary gaps, result
    `keys_quiet`; then a CPU window, result `focus_idle_cpu`.
16. Set the streamers (the first so many live sessions other than the focused
    one) to stream. Wait 1.5 s, read for 0.5 s.
17. **`keys_bg`**: typing with ordinary gaps, result `keys_bg`.
18. Set the focused session to stream too. Wait 1.5 s, read for 0.5 s.
19. **`keys_self`**: typing with ordinary gaps, result `keys_self`.
20. **`keys_burst`**: typing with fast gaps, result `keys_burst`.
21. **`cpu_stream`**: a CPU window, result `focus_stream_cpu`.
22. Leave focus (Control-Q), read for 1 s.
23. **`switch_bg`**: a switch window, result `switch_stream`, then a CPU
    window, result `list_stream_cpu`.
24. Set every session to idle.
25. Record the agent server's memory, total bytes, and load and pressure
    again.

Steps 14, 16, 18, 22 and 24 happen whenever any of the scenarios from step 13 on
was asked for, whether or not the window between them was. Each measured
window (steps 9, 11, 15, 17, 19, 20, 21, 23) records a mark: its result name
and its start and end on the monotonic clock. With signal profile on, each is
wrapped in a profile (section 12.3).

### 9.3 Ending

Whatever happened, in this order, each step running even if the one before
failed:

1. In the direct transport send `q` and read for 1 s. Close the terminal.
2. Take the private environment down (section 4.5).
3. If, and only if, every measurement completed and everything in steps 1
   and 2 succeeded, mark the result **finished** with the time.
4. Write the result file. It is written in every case, so a failed run
   leaves what it measured for diagnosis, without the finished mark.
5. Remove the binary's build directory if the driver built it.

### 9.4 Signals

A termination or hang-up signal makes the driver stop measuring, go through
9.3, and exit with status 128 plus the signal number. A further signal that
arrives during 9.3 does not interrupt it. An interrupt from the keyboard goes
through 9.3 likewise.

## 10. The result file

One JSON object. Fields a reimplementation MUST write, with these names, for
the table and the trace report to work on either implementation's files:

| Field | Content |
| --- | --- |
| `label`, `binary`, `sha256`, `version` | identity of what was measured |
| `transport` | `direct` or `tmux` |
| `size`, `live`, `streamers`, `archived`, `dead`, `groups`, `keys`, `switches`, `startup_seconds`, `cpu_seconds` | the settings; `size` is columns then rows; `streamers` is the number that really streamed |
| `started`, `finished` | wall-clock times; `finished` only as in 9.3 |
| `system_before`, `system_after` | the three load averages and the ten-second pressure averages for CPU, I/O and memory |
| `pids` | `manager`, `tmux_server`, `outer_tmux` (null in direct) |
| `startup`, `startup_bytes` | section 8.4 |
| `tmux_server_kb_start`, `tmux_server_kb_end` | section 3, null if the server was gone |
| `focused` | id of the focused session |
| `marks` | list of name, start, end per measured window |
| `scenarios` | an object keyed by result name, each as sections 7.6 and 8 describe |
| `total_bytes` | bytes received over the whole run |
| `hooks` | the trace and profile paths the run was given, when any |

## 11. Comparison runner and table

### 11.1 Runner

Given a results directory that does not exist yet, a transport, a number of
repeats and two or more binaries, it runs every binary once, then every
binary again, and so on, one run at a time, so that drift in the machine
falls on all of them alike. Repeat k uses seed k. Each run's label is the
binary's file name; its result and its log go into the results directory
under names made from the label, the transport and the repeat.

Extra driver arguments may be passed through an environment variable, except
the five the runner sets itself (binary, label, transport, seed, output),
which are refused in any spelling the driver would accept.

Refused before the directory is made: fewer than the four arguments, a repeat
count that is not a whole number of at least one, two binaries with one file
name.

It reports each run as done or failed as it goes. If no run finished it
prints no table and fails. Otherwise it prints the table, and its exit status
is failure if any run failed.

### 11.2 Table

Input: result files, or directories of them. Files that are not JSON, or not
a result, are skipped silently. A result without the finished mark is left
out and named on the error stream.

**Columns.** One per label and transport. Before anything is computed, every
column is checked: all its results MUST have the same binary hash and the
same value of every setting in section 10's settings row, and the same set of
scenario results. If any column fails, each of its files is listed with its
hash and settings and no table is printed. If nothing finished at all, that
is an error and not an empty table. Results from before a setting was
recorded compare equal to each other and unequal to results that record it.

**Latency rows**, for each of the two floors, the four typing windows, the
two switch windows and the two focus directions, when any result has it: p50
and p99 over *all samples of all repeats pooled*, one decimal. Where a
column's results carry no samples, the median of the per-run figures with the
range in brackets. Then, when any column has a non-zero count, a row of
missed keys (for typing) or timeouts (for switching), summed over repeats.
After the background-typing rows, a row saying how many sessions streamed.

**CPU rows**, for each CPU window: one row per process of section 8.3 that
any column has a reading for, then the terminal byte rate in KiB/s. Each cell
is the median of the repeats, with minimum and maximum in brackets when they
differ visibly.

**Further rows**: KiB written per key and manager CPU for quiet typing and
for typing while streaming; startup CPU percentages for the first ten seconds
(own, children) and total CPU-seconds; growth of the agent tmux server over
the run in MiB, from the results that have both readings.

**Format.** A Markdown table: a header naming each column with its transport
and number of repeats, then the rows. Below it, one line per column with the
load average and I/O pressure at the start of each repeat and the plain-PTY
floor median (pooled over all samples when every repeat kept them, otherwise
the median of the repeats' medians, a dash when no floor was measured).

**Added latency**, the figure a person compares, is a typing latency minus
the plain-PTY floor median.

## 12. The traced build

A second way of building the manager, for seeing where time goes. Numbers are
never quoted from it: it carries instrumentation.

### 12.1 How it is built

Without modifying the checkout, by substituting files at build time: the
manager's update function and its frame-preparing function are renamed in the
copies that are compiled, and wrappers with the original names are added,
together with a signal handler in the main package. If either function is no
longer declared exactly where expected, the build stops and says so. The
output path is taken relative to where the caller stands, and the directory
need not exist. A checkout path with spaces or quotes MUST work.

### 12.2 Trace lines

When a trace file is named in the environment, each update appends one line
of seven space-separated fields:

1. monotonic time at the *start* of the update, nanoseconds;
2. the message's type name;
3. how long the update took, nanoseconds;
4. how many frames were prepared during it;
5. total time preparing them, nanoseconds;
6. whether the frame text changed (`true` or `false`);
7. the process id.

The file is appended to, never truncated: the harness also runs the same
binary for one-shot commands, and several runs may share one file. A trace
that was asked for and cannot be opened or written ends the process with
status 2 and the reason. With no trace file named, the wrappers do nothing.

### 12.3 Profiles

When a profile directory is named in the environment:

- on the first user signal the process starts a profile (CPU by default, an
  execution trace when the mode variable says so) into a new file named
  `<mode>-<process id>-<two-digit sequence>.out`, created so that an existing
  file is never overwritten; once the profiler is running it creates an empty
  file of the same name ending `.started`;
- on the second user signal it stops the profile, closes the file, and
  creates an empty file ending `.done`.

Any failure to create or write a profile ends the process with status 2 and
the reason.

The driver, with signal profile on, sends the first signal before a window
and does not begin the window until a *new* `.started` file for that process
id appears (a directory used before may hold old ones); if none appears
within 5 s the run fails, which is also how an ordinary binary is detected.
After the window it sends the second signal and does not continue until the
matching `.done` file appears, failing the run after 30 s. While it waits it
keeps reading the terminal.

## 13. The trace report

Input: a trace file, a result file, optionally the name of a typing window.
Only the lines of the process id the result names as its manager are used;
malformed lines are skipped. A result with no process ids is refused.

**Per window** (each mark of the result): its length; the number of updates
that *began* in it and their rate; frames prepared and their rate; update
time in milliseconds and as a share of the window, counting only the part of
each update that ran inside the window (an update that straddles an edge
counts for the part inside); the median, 90th percentile and maximum frame
time, or a statement that no frame was built. Then up to fourteen message
types, ordered by time spent, each with count, rate, total time inside the
window, mean duration, frames and how many changed the frame. Percentiles in
this report are nearest-rank: the sample at index n × q of the sorted list,
capped at the last.

**Per key** (when a typing window is named; a window the result lacks is
refused and the available ones are listed): a timeline for the first six
keys, listing the updates that began from 2 ms before the key to 1 ms after
its echo, as offsets from the key. Then, over all keys, the median, 90th
percentile and maximum of:

- echo latency;
- time from the key to the start of its own key-message update, where the
  n-th key is matched to the first key message not already matched to an
  earlier key that began no earlier than 0.5 ms before the key was sent and
  before its echo was seen;
- frames prepared between key and echo;
- frame messages between key and echo, counting zero for a key with none;
- time from the key to the first frame message;
- time from the end of the last completed frame message to the echo;
- time the manager spent in updates between key and echo, counting every
  update that overlaps the interval for the part inside it.

When keys were sent before the previous key's echo, the report says how many,
and that the frame and busy figures count an update once for each key whose
interval holds it.

## 14. The tmux memory probe

Answers a separate question: does a tmux server keep memory for commands sent
the way the manager sends them? It involves no manager.

For each case it starts a private tmux server on its own socket (section 4's
rules apply) with one 254 by 61 pane running the stand-in agent, idle or
streaming as asked; warms up with about 200 requests; then, a given number of
times in a row on the same server, reads the server's memory, performs about
a given number of requests (default 2000), waits half a second and reads
again.

Cases: doing nothing for a comparable time; a capture of the pane with
escapes, by a forked command; eight such captures in one forked command; the
same capture through a control-mode client; a capture plus a status query
through a control client; a capture into a paste buffer that the server
writes to a file which is then read; a key sent through a control client; a
whole control client attaching, capturing once and detaching (a twentieth as
many steps as requests); a forked existence check; a forked pane listing.

A control-mode reply block that ends in an error fails the probe with tmux's
message; it is never counted as a completed request.

Output: tmux's version and the settings, then one row per case with the
growth of each repeat in kB, the mean growth per thousand steps, and the
number of steps per run. A case whose step is larger than one request is
counted by its steps.

Stopping follows section 4.5, including waiting briefly for a server that was
told to stop and still answers, keeping the directory if it never stops, and
never letting a failure of the cleanup hide the failure that caused it.
Counts below one are refused before any server starts.

## 15. Failure rules that apply everywhere

- A run that cannot measure what it was asked to measure fails; it never
  substitutes a default, records zero for something it could not read, or
  reports a partial run as a repeat.
- No tmux server started by the harness outlives it, whether it ends
  normally, by error or by signal.
- Nothing is written outside the private directory, the result location, the
  recording beside it and the trace and profile locations the caller named.
- Every refusal names what was refused and why, before any process is
  started where that is possible.

## 16. Equivalence and how to check a reimplementation

Two harnesses are equivalent when, run alternately on one quiet machine
against the same binary with the same arguments, they are indistinguishable
by the noise of either one. Concretely, with at least three interleaved
repeats each of the default workload:

1. The two floors' pooled medians agree within 0.2 ms.
2. For every typing and switch window, the pooled median and 99th percentile
   of one fall within the range spanned by the other's individual repeats, or
   within 10% of the other's pooled figure.
3. Mean send intervals agree with the distributions of 7.1: about 175 ms in
   ordinary typing and about 45 ms in fast typing, on a fast and on a slow
   binary alike. A slow binary MUST NOT show longer intervals.
4. CPU percentages and byte rates agree within the spread of repeats.
5. Either harness's table reads the other's result files and prints the same
   rows for them.

Behavioural checks, each of which a reimplementation SHOULD carry as an
automated test that needs no manager:

- typing at the stand-in agent alone: every key is timed; a counter split
  across reads or interrupted by colour sequences is still found;
- an agent held stopped does not stretch the send schedule, and on release
  one frame stops the clock for every key it reflects;
- a key with no frame for three seconds is missed and does not delay the
  rest; a frame read just after the limit is a miss;
- a counter ahead of the keys sent fails the window;
- a late send does not push later keys back;
- a window's gaps depend only on the seed and the window's name;
- a reversed switch press ignores a late marker of the abandoned row;
- a terminal query split across two reads is answered once;
- a program that exits while measured fails the run;
- every refusal in 9.1 and 11.1;
- pooling: unequal repeat sizes give the pooled median, not the median of
  medians; mismatched results in a column are refused; an unfinished result
  is left out and named;
- cleanup: a server that will not stop keeps its directory and fails the run;
  a signal during setup and during a window leaves no server and no
  directory, or the directory alone when keeping was asked for; a second
  signal does not cut the cleanup short.

For orientation only, from the machine this was developed on (a Debian 13
virtual machine, tmux 3.5a) with a reduced workload of 6 live sessions and 40
archived rows: plain-PTY floor median about 0.4 ms and plain tmux attach
about 1.1 ms; quiet typing median about 17 ms on one build and about 60 ms on
another; switching about 115 ms on both. These are not targets.

## 17. Known limits

- The stand-in agent is not a real CLI: it reproduces no redraw pattern,
  hooks or tool traffic of one.
- Latency is taken where the terminal is read, on the machine itself.
- The driver recognises two pieces of interface text (section 2.2). If the
  manager rewords either, the focus windows come back with fewer samples
  than asked for and the driver needs the new text.
- A trace shared across a reboot could in principle hold lines of another
  manager with the same process id at the same monotonic time; lines are not
  tagged with a run identifier.
- A termination signal that first arrives after measuring has completed,
  during the takedown, leaves the result marked finished while the exit
  status reports the signal.
- Results from before keys were sent on a fixed schedule are not comparable
  with later ones.
