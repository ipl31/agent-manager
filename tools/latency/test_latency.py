import contextlib
import io
import json
import os
import random
import re
import shlex
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from pathlib import Path
from unittest import mock

import latency

HERE = Path(__file__).resolve().parent


def running(pid):
    """Whether a process is still at work: one that has exited and waits to be reaped is not."""
    try:
        return Path(f"/proc/{pid}/stat").read_text(encoding="utf-8").rsplit(")", 1)[1].split()[0] != "Z"
    except OSError:
        return False


def gone(pid, within=5):
    deadline = time.monotonic() + within
    while running(pid) and time.monotonic() < deadline:
        time.sleep(0.05)
    return not running(pid)


class Wire:
    """Stands in for a Tui under type_keys: a PTY whose far end echoes when read(wire, timeout) says so."""

    base = 0

    def __init__(self, read):
        self.read = read
        self.out = bytearray()
        self.keys = self.echoed = 0

    @property
    def end(self):
        return len(self.out)

    def send(self, _key):
        self.keys += 1

    def next_chunk(self, timeout):
        return self.read(self, timeout)

    def echo(self):
        self.echoed = self.keys
        self.out += b"#%06d#" % self.keys
        return latency.now_ns()


class Percentiles(unittest.TestCase):
    def test_interpolates_between_samples(self):
        self.assertEqual(latency.pct([10, 20, 30, 40], 0.5), 25)
        self.assertAlmostEqual(latency.pct([10, 20, 30, 40], 0.99), 39.7)
        self.assertEqual(latency.pct([7], 0.99), 7)
        self.assertIsNone(latency.pct([], 0.5))

    def test_summary_of_no_samples_says_so(self):
        self.assertEqual(latency.summary([]), {"n": 0})
        self.assertEqual(latency.summary([1.0, 3.0])["p50"], 2.0)


class Cpu(unittest.TestCase):
    def test_a_process_that_went_away_has_no_reading(self):
        child = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"])
        self.addCleanup(child.wait)
        self.addCleanup(child.kill)
        self.assertIsNotNone(latency.proc_cpu(child.pid))
        window = latency.CpuWindow({"manager": child.pid, "tmux_server": os.getpid(), "outer_tmux": None})
        child.kill()
        child.wait()
        used = window.stop()
        # Not the negative figure that subtracting its starting counter from nothing gave.
        self.assertIsNone(used["manager"])
        self.assertIsNone(used["manager_self"])
        self.assertGreaterEqual(used["tmux_server"], 0)
        self.assertNotIn("outer_tmux", used)
        self.assertIsNone(latency.proc_cpu(child.pid))
        self.assertIsNone(latency.proc_mem_kb(child.pid))
        self.assertGreater(latency.proc_mem_kb(os.getpid()), 0)

    def test_own_and_childrens_cpu_come_from_one_read(self):
        own, reaped = latency.proc_cpu_parts(os.getpid())
        self.assertGreater(own, 0)
        self.assertGreaterEqual(reaped, 0)
        self.assertGreaterEqual(latency.proc_cpu(os.getpid()), own + reaped)
        self.assertIsNone(latency.proc_cpu_parts(2 ** 22 + 1))

    def test_startup_figures_come_from_the_counters_between_two_samples(self):
        # Sampled every 1.25 s for 40 s: the manager uses half a core for 10 s and then none, its children a fifth of one throughout.
        samples = [(index * 1.25, min(index * 1.25, 10) * 0.5, index * 1.25 * 0.2) for index in range(33)]
        startup = latency.startup_summary(samples, 40)
        self.assertEqual((startup["self_pct_first10"], startup["children_pct_first10"]), (50.0, 20.0))
        self.assertEqual((startup["self_pct_10_30"], startup["children_pct_10_30"]), (0.0, 20.0))
        self.assertEqual((startup["self_pct_after30"], startup["children_pct_after30"]), (0.0, 20.0))
        # 5 s of its own and 8 s of its children's, where adding 32 samples as if each were a second gave 10.4.
        self.assertEqual(startup["cpu_s_total"], 13.0)
        self.assertEqual((len(startup["series"]), startup["series"][0], startup["series_at"][0]), (32, [50.0, 20.0], 1.25))

    def test_a_watch_shorter_than_a_window_leaves_that_window_empty(self):
        samples = [(index * 1.25, index * 1.25 * 0.5, 0.0) for index in range(5)]
        startup = latency.startup_summary(samples, 5)
        self.assertEqual(startup["self_pct_first10"], 50.0)
        self.assertIsNone(startup["self_pct_10_30"])
        self.assertIsNone(startup["self_pct_after30"])

    def test_a_startup_watch_shorter_than_a_second_does_not_pump_a_whole_one(self):
        tui = mock.Mock()
        tui.pump.side_effect = time.sleep
        samples = latency.watch_startup(tui, os.getpid(), time.monotonic(), 0.1)
        self.assertLessEqual(max(asked.args[0] for asked in tui.pump.call_args_list), 0.1)
        self.assertEqual(samples[0], (0.0, 0.0, 0.0))
        self.assertLess(samples[-1][0], 0.6)

    def test_cpu_a_process_used_before_it_was_first_looked_at_is_in_its_startup(self):
        launched = time.monotonic()
        early = subprocess.Popen([sys.executable, "-c", "import time\nwhile time.process_time() < 0.3:\n    pass\ntime.sleep(60)"])
        self.addCleanup(early.wait)
        self.addCleanup(early.kill)
        deadline = time.monotonic() + 20
        while latency.proc_cpu(early.pid) < 0.25 and time.monotonic() < deadline:
            time.sleep(0.05)
        tui = mock.Mock()
        tui.pump.side_effect = time.sleep
        seconds = time.monotonic() - launched + 0.2
        startup = latency.startup_summary(latency.watch_startup(tui, early.pid, launched, seconds), seconds)
        # All of it was used before the watch began, and a watch that took its first reading for nothing saw none of it.
        self.assertGreaterEqual(startup["cpu_s_total"], 0.25)
        self.assertGreater(startup["self_pct_first10"], 0)

    def test_bytes_to_the_terminal_are_a_rate_over_the_time_that_passed(self):
        class Descheduled:
            total = 0

            def pump(self, seconds):
                time.sleep(seconds * 2)
                self.total += 2048

        rates = latency.cpu_and_bytes(Descheduled(), {"manager": os.getpid()}, 0.2)
        # 2048 bytes in 0.4 s, where dividing by the 0.2 s asked for gave 10240.
        self.assertLess(rates["bytes_per_s"], 7000)
        self.assertGreaterEqual(rates["manager_self"], 0)

    def test_a_process_that_exited_and_was_not_reaped_is_not_running(self):
        child = subprocess.Popen([sys.executable, "-c", "pass"])
        self.addCleanup(child.wait)
        self.assertTrue(gone(child.pid))
        self.assertTrue(os.path.exists(f"/proc/{child.pid}"), "the child was reaped, so this did not look at a zombie")


class Groups(unittest.TestCase):
    def test_one_group_takes_every_session(self):
        self.assertEqual({latency.group_of(index, ["g00"]) for index in range(12)}, {"g00"})

    def test_sessions_past_the_sixth_go_round_the_next_five_groups(self):
        names = [f"g{index:02d}" for index in range(18)]
        self.assertEqual([latency.group_of(index, names) for index in range(6)], ["g00"] * 6)
        self.assertEqual({latency.group_of(index, names) for index in range(6, 12)}, {"g01", "g02", "g03", "g04", "g05"})
        self.assertEqual(latency.group_of(6, names[:2]), "g01")


class Tools(unittest.TestCase):
    def test_a_program_that_is_not_installed_is_named(self):
        with mock.patch.object(latency.shutil, "which", return_value=None), self.assertRaises(SystemExit) as refused:
            latency.tool("tmux")
        self.assertIn("tmux is not on PATH", str(refused.exception))


class LiveServer(unittest.TestCase):
    def test_a_live_server_that_does_not_answer_is_not_waited_for(self):
        silent = subprocess.TimeoutExpired("tmux", 5)
        with mock.patch.object(latency.os.path, "exists", return_value=True), \
                mock.patch.object(latency.subprocess, "run", side_effect=silent) as asked:
            self.assertEqual(latency.live_sessions(), latency.UNANSWERED)
        self.assertGreater(asked.call_args.kwargs["timeout"], 0)


class Queries(unittest.TestCase):
    # Writes each argument, given in hex, 0.3 s after the one before, then says what it was sent back.
    ASKS = ("import os, sys, time, tty\n"
            "tty.setraw(0)\n"
            "for part in sys.argv[1:]:\n"
            "    os.write(1, bytes.fromhex(part))\n"
            "    time.sleep(0.3)\n"
            "os.write(1, b'answers=' + os.read(0, 64).replace(b'\\x1b', b'ESC') + b'.')\n"
            "time.sleep(30)\n")

    def answered(self, *parts):
        tui = latency.Tui([sys.executable, "-c", self.ASKS, *(part.hex() for part in parts)], dict(os.environ), 80, 24, tempfile.gettempdir(),
                          answer_queries=True)
        self.addCleanup(tui.close)
        seen, _ = tui.wait_regex(re.compile(rb"answers=[^.]*\."), 0, 5)
        self.assertIsNotNone(seen, "the program was sent no answer")
        return bytes(tui.out)

    def test_a_query_that_comes_in_two_reads_is_answered_once(self):
        self.assertIn(b"answers=ESC[1;1R.", self.answered(b"\x1b[", b"6n", b"more"))

    def test_the_longest_query_cut_one_byte_short_is_answered_once(self):
        self.assertIn(b"answers=ESC]11;rgb:0f0f/1111/1515ESC\\.", self.answered(b"\x1b]11;?\x1b", b"\\", b"more"))


class Recording(unittest.TestCase):
    def test_a_recording_that_cannot_be_opened_starts_no_child(self):
        with tempfile.TemporaryDirectory() as folder, mock.patch.object(latency.subprocess, "Popen") as started:
            with self.assertRaises(OSError):
                latency.Tui([sys.executable, "-c", "pass"], dict(os.environ), 80, 24, folder,
                            record=str(Path(folder, "missing", "run.raw")))
        started.assert_not_called()


class Exit(unittest.TestCase):
    def test_a_program_that_exits_while_measured_fails_the_measurement(self):
        tui = latency.Tui([sys.executable, "-c", "print('gone')"], dict(os.environ), 80, 24, tempfile.gettempdir())
        self.addCleanup(tui.close)
        with self.assertRaises(RuntimeError) as failed:
            tui.settle(0.5, 10)
        self.assertIn("exited (status 0) while it was being measured", str(failed.exception))
        self.assertIn(b"gone", bytes(tui.out))

    def test_a_program_the_run_is_closing_may_exit(self):
        tui = latency.Tui([sys.executable, "-c", "print('gone')"], dict(os.environ), 80, 24, tempfile.gettempdir())
        self.addCleanup(tui.close)
        tui.closing = True
        self.assertTrue(tui.settle(0.5, 10))


@unittest.skipUnless(shutil.which("tmux"), "tmux is not installed")
class PrivateWorld(unittest.TestCase):
    """Env against a real tmux, on the sockets of its own private directory."""

    def world(self, here=HERE):
        with mock.patch.object(latency, "HERE", here):
            env = latency.Env(sys.executable)
        self.addCleanup(self.take_down, env)
        return env

    @staticmethod
    def take_down(env):
        # Not a removal of the directory: a test that failed before it closed its world has servers in it.
        if env.root.exists():
            env.close()

    def floor_server(self, env):
        floor = str(env.sockdir / "floor")
        env.run(["tmux", "-f", "/dev/null", "-S", floor, "new-session", "-d", "-s", "floor", "sleep 60"])
        server = env.tmux_server_pid(floor)
        self.assertIsNotNone(server)
        return server

    def test_the_fake_agent_starts_from_a_checkout_whose_path_needs_quoting(self):
        folder = tempfile.mkdtemp(prefix="aml-test-")
        self.addCleanup(shutil.rmtree, folder, ignore_errors=True)
        awkward = Path(folder, "it's a checkout")
        awkward.mkdir()
        shutil.copy(HERE / "fake_agent.py", awkward)
        env = self.world(awkward)
        tui = latency.Tui([str(env.bin / "codex")], dict(env.env, FAKE_ID="quoted"), 120, 40, env.root)
        self.addCleanup(tui.close)
        self.assertTrue(tui.settle(0.3, 10), "the fake agent never went quiet")
        self.assertIn(b"PANE=quoted=", bytes(tui.out))

    def test_a_socket_path_tmux_would_not_use_is_refused(self):
        # tmux falls back to the default socket when the path is too long, which is the user's own server.
        deep = Path(tempfile.mkdtemp(prefix="aml-test-"), "d" * 80)
        self.addCleanup(shutil.rmtree, deep.parent, ignore_errors=True)
        deep.mkdir()
        with mock.patch.object(latency.tempfile, "mkdtemp", return_value=str(deep)), mock.patch.object(latency.Env, "run") as ran:
            with self.assertRaises(SystemExit) as refused:
                latency.Env(sys.executable)
        self.assertIn("socket path too long", str(refused.exception))
        ran.assert_not_called()
        self.assertFalse(deep.exists(), "a world that was refused was left behind")

    def test_a_tmux_that_does_not_land_on_the_private_socket_is_refused(self):
        made = []
        real = tempfile.mkdtemp

        def recorded(**kwargs):
            made.append(real(**kwargs))
            return made[-1]

        # A tmux that starts nothing leaves no probe socket where -L should have put it.
        with mock.patch.object(latency.tempfile, "mkdtemp", side_effect=recorded), mock.patch.object(latency.Env, "run", return_value=""):
            with self.assertRaises(SystemExit) as refused:
                latency.Env(sys.executable)
        for root in made:
            self.addCleanup(shutil.rmtree, root, ignore_errors=True)
        self.assertIn("refusing to continue", str(refused.exception))
        self.assertEqual([root for root in made if os.path.exists(root)], [], "a world that was refused was left behind")

    def test_a_world_interrupted_while_it_is_set_up_is_kept_when_asked(self):
        said = io.StringIO()
        with mock.patch.object(latency.Env, "prepare", side_effect=KeyboardInterrupt), contextlib.redirect_stderr(said):
            with self.assertRaises(KeyboardInterrupt):
                latency.Env(sys.executable, keep=True)
        root = Path(said.getvalue().split()[-1])
        self.addCleanup(shutil.rmtree, root, ignore_errors=True)
        self.assertEqual(said.getvalue().split()[0], "kept")
        self.assertTrue((root / "h").is_dir(), "--keep did not keep the files of a run that was interrupted in its setup")

    def test_closing_stops_every_server_on_a_private_socket(self):
        env = self.world()
        # The floor's server, which a floor that fails part way leaves behind.
        server = self.floor_server(env)
        self.assertTrue(env.close())
        self.assertTrue(gone(server), "the floor's tmux server outlived the run")
        self.assertFalse(env.root.exists())

    def test_the_floors_keep_every_sample_for_pooling(self):
        measured = latency.floors(self.world(), (100, 30), 3, 1)
        for name in ("floor_direct", "floor_tmux"):
            floor = measured[name]
            self.assertEqual((name, floor["n"], floor["missed"], len(floor["raw"])), (name, 3, 0, 3))

    def test_a_server_that_is_not_seen_to_stop_keeps_its_directory(self):
        real = subprocess.run
        for name, answer in (("refuses", subprocess.CompletedProcess([], 1, b"", b"")), ("hangs", subprocess.TimeoutExpired("tmux", 20))):
            with self.subTest(name):
                env = self.world()
                server = self.floor_server(env)

                def told(argv, answer=answer, **kwargs):
                    if argv[-1] != "kill-server":
                        return real(argv, **kwargs)
                    if isinstance(answer, Exception):
                        raise answer
                    return answer

                said = io.StringIO()
                with mock.patch.object(latency.subprocess, "run", side_effect=told), contextlib.redirect_stderr(said):
                    self.assertFalse(env.close())
                self.assertIn("did not stop", said.getvalue())
                self.assertTrue(running(server))
                self.assertTrue(env.root.exists(), "the directory was removed from under a server that is still running")

    def test_a_socket_whose_server_had_already_stopped_does_not_keep_the_directory(self):
        env = self.world()
        left = socket.socket(socket.AF_UNIX)
        left.bind(str(env.sockdir / "floor"))
        left.close()
        self.assertTrue(env.close())
        self.assertFalse(env.root.exists())

    def test_a_live_server_that_did_not_answer_is_not_said_to_have_changed(self):
        env = self.world()
        env.live_before = latency.UNANSWERED
        said = io.StringIO()
        with mock.patch.object(latency, "live_sessions", return_value=["am_0000 1"]), contextlib.redirect_stderr(said):
            self.assertTrue(env.close())
        self.assertIn("did not answer", said.getvalue())
        self.assertNotIn("session list changed", said.getvalue())


class KeyToEcho(unittest.TestCase):
    """The measurement without the manager: the fake agent alone on a PTY."""

    def setUp(self):
        self.root = tempfile.mkdtemp(prefix="aml-test-")
        self.addCleanup(shutil.rmtree, self.root, ignore_errors=True)
        env = {"PATH": os.environ["PATH"], "TERM": "xterm-256color", "FAKE_CTL_DIR": self.root, "FAKE_ID": "unit"}
        self.tui = latency.Tui([sys.executable, str(HERE / "fake_agent.py")], env, 120, 40, self.root)
        self.addCleanup(self.tui.close)
        self.assertTrue(self.tui.settle(0.3, 10), "the fake agent never went quiet")

    def held(self, seconds):
        """Stops the fake agent, as a program that is slow to echo, and lets it go on after seconds."""
        os.kill(self.tui.proc.pid, signal.SIGSTOP)
        release = threading.Timer(seconds, os.kill, (self.tui.proc.pid, signal.SIGCONT))
        self.addCleanup(release.join)
        self.addCleanup(release.cancel)
        release.start()

    def test_each_key_is_timed_to_the_counter_that_reflects_it(self):
        self.assertIn(b"PANE=unit=", bytes(self.tui.out))
        timed, missed, count, sent = latency.type_keys(self.tui, 0, 5, lambda rng: 0.02, random.Random(1))
        self.assertEqual((len(timed), missed, count), (5, 0, 5))
        self.assertIn(b"xxxxx#000005#", bytes(self.tui.out))
        for milliseconds in timed:
            self.assertGreater(milliseconds, 0)
            self.assertLess(milliseconds, 3000)
        self.assertEqual([round((seen - start) / 1e6, 6) for start, seen in sent], [round(milliseconds, 6) for milliseconds in timed])

    def test_a_slow_echo_does_not_stretch_the_send_schedule(self):
        self.held(0.8)
        timed, missed, count, sent = latency.type_keys(self.tui, 0, 10, lambda rng: 0.02, random.Random(1))
        self.assertEqual((len(timed), missed, count), (10, 0, 10))
        starts = [start for start, _ in sent]
        # Ten keys 20 ms apart. Waiting for each echo before the next key put the second key 800 ms after the first.
        self.assertLess((starts[-1] - starts[0]) / 1e6, 500)
        self.assertGreater(min(timed), 250)

    def test_a_frame_that_skips_counters_stops_the_clock_for_every_key_it_reflects(self):
        self.held(0.8)
        _, missed, _, sent = latency.type_keys(self.tui, 0, 10, lambda rng: 0.02, random.Random(1))
        # The agent read all ten keys at once and drew one composer row: the counters before the tenth never showed.
        self.assertNotIn(b"#000009#", bytes(self.tui.out))
        self.assertEqual((missed, len({seen for _, seen in sent})), (0, 1))

    def test_a_key_that_is_given_up_on_does_not_hold_up_the_keys_after_it(self):
        self.held(1.0)
        timed, missed, count, _ = latency.type_keys(self.tui, 0, 40, lambda rng: 0.05, random.Random(1), timeout=0.3)
        # Sent over 2 s: the keys of the first 0.7 s are given up on while the agent is held, and the ones after it
        # goes on are timed. One at a time, three were given up on in that second and every later one was timed.
        self.assertEqual((len(timed) + missed, count), (40, 40))
        self.assertGreaterEqual(missed, 10)
        self.assertGreaterEqual(len(timed), 5)

    def test_a_counter_ahead_of_the_keys_sent_fails_the_measurement(self):
        latency.type_keys(self.tui, 0, 2, lambda rng: 0.02, random.Random(1))
        # The harness believes the agent has seen no key; it has seen two, so any frame would do for the next one.
        with self.assertRaises(RuntimeError) as failed:
            latency.type_keys(self.tui, 0, 1, lambda rng: 0.02, random.Random(1))
        self.assertIn("counted 3 keys and 1 were sent", str(failed.exception))

    def test_a_counter_written_in_pieces_is_still_found(self):
        # A busy tmux client picks a row back up mid-token and sets the colors again.
        since = self.tui.end
        self.tui.out += b"xxxx#0\x1b(B\x1b[m\x1b[38;5;188m\x1b[48;5;232m00458#  "
        self.assertEqual(latency.newest_counter(self.tui, since), (458, self.tui.end - 2))
        self.assertEqual(latency.newest_counter(self.tui, self.tui.end - 2), (None, self.tui.end - 2))

    def test_the_last_counter_of_a_read_is_the_one_on_screen(self):
        # Two frames in one read: the keys up to the later counter are all echoed by it.
        since = self.tui.end
        self.tui.out += b"x#000005#\x1b[2;1Hxxx#000007#"
        self.assertEqual(latency.newest_counter(self.tui, since), (7, self.tui.end))

    def test_a_counter_cut_by_the_end_of_a_read_is_found_with_the_next(self):
        since = self.tui.end
        self.tui.out += b"xxxx#0004"
        self.assertEqual(latency.newest_counter(self.tui, since), (None, since))
        self.tui.out += b"59#"
        self.assertEqual(latency.newest_counter(self.tui, since), (459, self.tui.end))

    def test_a_counter_that_never_shows_is_a_miss(self):
        # The harness believes the agent has already seen 40 keys; it has seen none.
        timed, missed, _, sent = latency.type_keys(self.tui, 40, 1, lambda rng: 0.02, random.Random(1), timeout=0.3)
        self.assertEqual((timed, missed, sent), ([], 1, []))

    def test_stream_mode_keeps_writing_and_keys_are_still_timed(self):
        Path(self.root, "unit.mode").write_text("stream\n", encoding="utf-8")
        before = self.tui.total
        self.tui.pump(1.5)
        self.assertGreater(self.tui.total - before, 2000, "no output arrived in stream mode")
        timed, missed, _, _ = latency.type_keys(self.tui, 0, 3, lambda rng: 0.02, random.Random(1))
        self.assertEqual((len(timed), missed), (3, 0))


class Schedule(unittest.TestCase):
    """type_keys against a wire that is read late."""

    def test_an_echo_read_after_its_key_was_due_to_be_given_up_on_is_a_miss(self):
        def after_the_deadline(wire, _timeout):
            time.sleep(0.1)
            return wire.echo()

        timed, missed, _, sent = latency.type_keys(Wire(after_the_deadline), 0, 1, lambda rng: 0.0, random.Random(1), timeout=0.05)
        self.assertEqual((timed, missed, sent), ([], 1, []))

    def test_a_read_that_is_too_late_for_one_key_still_times_a_newer_one(self):
        def after_the_first_deadline(wire, timeout):
            if wire.keys < 2:
                time.sleep(max(timeout, 0))
                return None
            time.sleep(0.2)
            return wire.echo()

        # The second key goes 0.4 s after the first; the echo of both is read 0.6 s after the first and 0.2 s after the second.
        timed, missed, _, _ = latency.type_keys(Wire(after_the_first_deadline), 0, 2, lambda rng: 0.4, random.Random(1), timeout=0.5)
        self.assertEqual((len(timed), missed), (1, 1))
        self.assertLess(timed[0], 500)

    def test_a_key_sent_late_does_not_put_off_the_keys_after_it(self):
        def woken_late(wire, timeout):
            if wire.echoed < wire.keys:
                return wire.echo()
            time.sleep(max(timeout, 0) + 0.02)
            return None

        _, missed, _, sent = latency.type_keys(Wire(woken_late), 0, 10, lambda rng: 0.05, random.Random(1))
        # Every send is 20 ms late. Counted from the send before, that is 70 ms a key; counted from when each was due, 50.
        self.assertEqual((missed, len(sent)), (0, 10))
        self.assertLess((sent[-1][0] - sent[0][0]) / 1e6, 540)

    def test_a_window_draws_the_same_numbers_whatever_was_drawn_before_it(self):
        def burst():
            rng = latency.window_rng(7, "keys_burst")
            return [latency.burst_gap(rng) for _ in range(5)]

        first = burst()
        latency.window_rng(7, "switch_idle").random()
        self.assertEqual(burst(), first)
        self.assertNotEqual(latency.window_rng(7, "keys_self").random(), latency.window_rng(7, "keys_burst").random())
        self.assertNotEqual(latency.window_rng(8, "keys_burst").random(), latency.window_rng(7, "keys_burst").random())


class Switches(unittest.TestCase):
    """time_switches against a list of two rows that handles one key at a time, as the manager's Update does."""

    # j brings pane b's preview after 0.75 s, later than the press waits for it; k brings pane a's back at once.
    LIST = ("import os, time, tty\n"
            "tty.setraw(0)\n"
            "os.write(1, b'PANE=aaaaaaaa=')\n"
            "while True:\n"
            "    down = os.read(0, 1) == b'j'\n"
            "    time.sleep(0.75 if down else 0.05)\n"
            "    os.write(1, b'PANE=bbbbbbbb=' if down else b'PANE=aaaaaaaa=')\n")

    # At the end of the list: the first j moves nothing, k brings pane c's preview late, and the next j brings pane a's back.
    END = ("import os, time, tty\n"
           "tty.setraw(0)\n"
           "os.write(1, b'PANE=aaaaaaaa=')\n"
           "os.read(0, 1)\n"
           "os.read(0, 1)\n"
           "time.sleep(0.75)\n"
           "os.write(1, b'PANE=cccccccc=')\n"
           "os.read(0, 1)\n"
           "time.sleep(0.05)\n"
           "os.write(1, b'PANE=aaaaaaaa=')\n"
           "time.sleep(30)\n")

    def listed(self, program):
        tui = latency.Tui([sys.executable, "-c", program], dict(os.environ), 80, 24, tempfile.gettempdir())
        self.addCleanup(tui.close)
        self.assertIsNotNone(tui.wait_for(b"PANE=aaaaaaaa=", 0, 10))
        return tui

    def test_after_two_presses_in_a_row_that_brought_nothing_the_pane_that_was_left_is_still_the_one_waited_for(self):
        tui = self.listed(self.END)
        # Both j at 0.1 s and k at 0.7 s are given up on; the second j is pressed at 1.3 s, pane c shows at 1.45 s and pane a at 1.5 s.
        timed, missed, flips, shown = latency.time_switches(tui, 1, random.Random(1), b"aaaaaaaa", timeout=0.5, pause=(0.1, 0.1))
        self.assertEqual((len(timed), missed, flips, shown), (1, 2, 2, b"aaaaaaaa"))

    def test_a_preview_that_comes_late_for_a_row_given_up_on_is_not_taken_for_the_turned_key(self):
        tui = self.listed(self.LIST)
        # j at 0.1 s is given up on at 0.6 s and k is pressed at 0.7 s; pane b shows at 0.85 s and pane a at 0.9 s.
        timed, missed, flips, shown = latency.time_switches(tui, 1, random.Random(1), b"aaaaaaaa", timeout=0.5, pause=(0.1, 0.1))
        self.assertEqual((len(timed), missed, flips, shown), (1, 1, 1, b"aaaaaaaa"))


class FakeAgent(unittest.TestCase):
    def agent(self, *argv):
        return subprocess.run([sys.executable, str(HERE / "fake_agent.py"), *argv], stdin=subprocess.DEVNULL, capture_output=True, text=True,
                              check=False)

    def test_it_answers_the_version_question_the_manager_asks(self):
        done = self.agent("--version")
        self.assertEqual((done.returncode, done.stdout.split()[0]), (0, "codex-cli"))

    def test_it_declines_the_subcommands_it_does_not_play(self):
        self.assertEqual(self.agent("app-server").returncode, 1)

    def test_it_does_not_start_without_a_terminal(self):
        done = self.agent()
        self.assertEqual((done.returncode, done.stdout), (1, ""))

    def test_the_counter_stays_on_the_composer_row_of_a_narrow_pane(self):
        root = tempfile.mkdtemp(prefix="aml-test-")
        self.addCleanup(shutil.rmtree, root, ignore_errors=True)
        env = {"PATH": os.environ["PATH"], "TERM": "xterm-256color", "FAKE_CTL_DIR": root, "FAKE_ID": "narrow"}
        tui = latency.Tui([sys.executable, str(HERE / "fake_agent.py")], env, 40, 20, root)
        self.addCleanup(tui.close)
        self.assertTrue(tui.settle(0.3, 10))
        timed, missed, _, _ = latency.type_keys(tui, 0, 45, lambda rng: 0.005, random.Random(1))
        self.assertEqual((len(timed), missed), (45, 0))
        # Two cells of prompt, the typed tail, eight of counter and the cursor after it: 40 columns at most.
        drawn = re.findall(rb" (x*)#000045#", bytes(tui.out))
        self.assertEqual(len(drawn[-1]), 29)


class Arguments(unittest.TestCase):
    def refused(self, *argv):
        said = io.StringIO()
        with mock.patch.object(sys, "argv", ["latency.py", *argv]), contextlib.redirect_stderr(said):
            with self.assertRaises(SystemExit) as stopped:
                latency.main()
        return stopped.exception.code, said.getvalue()

    def test_no_groups_is_refused_before_anything_starts(self):
        code, said = self.refused("--binary", sys.executable, "--groups", "0")
        self.assertEqual(code, 2)
        self.assertIn("--groups must be at least 1", said)

    def test_no_live_session_is_refused_before_anything_starts(self):
        code, said = self.refused("--binary", sys.executable, "--live", "0")
        self.assertEqual(code, 2)
        self.assertIn("--live must be at least 1", said)

    def test_more_streamers_than_there_are_other_sessions_is_refused(self):
        for streamers in ("6", "-1"):
            with self.subTest(streamers):
                code, said = self.refused("--binary", sys.executable, "--live", "6", "--streamers", streamers)
                self.assertEqual(code, 2)
                self.assertIn("--streamers must be from 0 to 5", said)

    def test_the_streamers_nobody_asked_for_fit_a_small_workspace(self):
        # Refused for its scenario, which is looked at after the streamers.
        _, said = self.refused("--binary", sys.executable, "--live", "4", "--scenarios", "nope")
        self.assertIn("--scenarios has 'nope'", said)

    def test_a_cpu_window_of_no_length_is_refused(self):
        for seconds in ("0", "-1", "nan", "inf"):
            with self.subTest(seconds):
                code, said = self.refused("--binary", sys.executable, "--cpu-seconds", seconds)
                self.assertEqual(code, 2)
                self.assertIn("--cpu-seconds must be a finite number above 0", said)

    def test_a_startup_watch_that_would_not_end_or_has_no_length_to_write_is_refused(self):
        for seconds in ("-1", "nan", "inf"):
            with self.subTest(seconds):
                code, said = self.refused("--binary", sys.executable, "--startup-seconds", seconds)
                self.assertEqual(code, 2)
                self.assertIn("--startup-seconds must be a finite number, 0 or more", said)

    def test_a_scenario_that_does_not_exist_is_refused(self):
        code, said = self.refused("--binary", sys.executable, "--scenarios", "idle,keys_quite")
        self.assertEqual(code, 2)
        self.assertIn("--scenarios has 'keys_quite'", said)

    def test_one_scenario_and_no_startup_watch_may_be_asked_for(self):
        # Refused for the recording's name, which is looked at after the scenarios and the watch.
        _, said = self.refused("--binary", sys.executable, "--scenarios", "switch_bg", "--startup-seconds", "0", "--record", "--out", "/tmp/run.raw")
        self.assertIn("give --out another name", said)

    def test_a_build_that_fails_leaves_no_build_directory(self):
        made = []
        real = tempfile.mkdtemp

        def recorded(**kwargs):
            made.append(real(**kwargs))
            return made[-1]

        for number in (signal.SIGTERM, signal.SIGHUP):
            self.addCleanup(signal.signal, number, signal.getsignal(number))
        failed = subprocess.CalledProcessError(1, "go")
        with mock.patch.object(sys, "argv", ["latency.py"]), mock.patch.object(latency.tempfile, "mkdtemp", side_effect=recorded), \
                mock.patch.object(latency.subprocess, "run", side_effect=failed), self.assertRaises(subprocess.CalledProcessError):
            latency.main()
        for root in made:
            self.addCleanup(shutil.rmtree, root, ignore_errors=True)
        self.assertEqual([os.path.exists(root) for root in made], [False])

    def test_a_recording_that_would_be_written_over_by_the_result_is_refused(self):
        code, said = self.refused("--binary", sys.executable, "--record", "--out", "/tmp/run.raw")
        self.assertEqual(code, 2)
        self.assertIn("give --out another name", said)

    def test_profiling_with_nowhere_to_write_a_profile_is_refused(self):
        with mock.patch.dict(os.environ):
            os.environ.pop("AM_LATENCY_PROFILE_DIR", None)
            code, said = self.refused("--binary", sys.executable, "--signal-profile")
        self.assertEqual(code, 2)
        self.assertIn("AM_LATENCY_PROFILE_DIR", said)

    def test_profiling_scenarios_that_have_no_window_is_refused(self):
        with mock.patch.dict(os.environ, AM_LATENCY_PROFILE_DIR="/tmp/profiles"):
            code, said = self.refused("--binary", sys.executable, "--signal-profile", "--scenarios", "floor,focus")
        self.assertEqual(code, 2)
        self.assertIn("needs a scenario that has a window to profile", said)

    def test_a_system_without_proc_is_refused(self):
        with mock.patch.object(latency.sys, "platform", "darwin"):
            code, _ = self.refused("--binary", sys.executable)
        self.assertIn("Linux only", code)


class Profiles(unittest.TestCase):
    """The two signals against a program that answers them the way a traced binary does, or stops short of it."""

    # SIGUSR1 makes the profile, and its acknowledgement when told "starts"; SIGUSR2 takes 0.3 s over the end of
    # the profile, and acknowledges it when told "finishes".
    HOOK = ("import os, pathlib, signal, sys, time\n"
            "stem = pathlib.Path(sys.argv[1], f'cpu-{os.getpid()}-02')\n"
            "def start(*_):\n"
            "    stem.with_suffix('.out').touch()\n"
            "    if 'starts' in sys.argv:\n"
            "        stem.with_suffix('.started').touch()\n"
            "def stop(*_):\n"
            "    time.sleep(0.3)\n"
            "    if 'finishes' in sys.argv:\n"
            "        stem.with_suffix('.done').touch()\n"
            "signal.signal(signal.SIGUSR1, start)\n"
            "signal.signal(signal.SIGUSR2, stop)\n"
            "print('ready', flush=True)\n"
            "time.sleep(60)\n")

    def hooked(self, *does):
        folder = Path(tempfile.mkdtemp(prefix="aml-test-"))
        self.addCleanup(shutil.rmtree, folder, ignore_errors=True)
        said, says = os.pipe()
        self.addCleanup(os.close, said)
        child = subprocess.Popen([sys.executable, "-c", self.HOOK, str(folder), *does], stdout=says)
        os.close(says)
        self.addCleanup(child.wait)
        self.addCleanup(child.kill)
        self.assertEqual(os.read(said, 6), b"ready\n")
        # What an earlier process of the same pid left in a folder that is used again.
        for suffix in (".out", ".started", ".done"):
            (folder / f"cpu-{child.pid}-01{suffix}").touch()
        return child.pid, folder

    def test_a_profile_whose_profiler_was_not_seen_to_start_is_not_a_start(self):
        pid, folder = self.hooked()
        with self.assertRaises(RuntimeError) as failed:
            latency.start_profile(pid, folder, patience=1.0)
        self.assertIn("started no profile", str(failed.exception))
        self.assertTrue((folder / f"cpu-{pid}-02.out").exists())

    def test_a_start_is_the_acknowledgement_of_this_window_s_profile(self):
        pid, folder = self.hooked("starts")
        self.assertEqual(latency.start_profile(pid, folder), folder / f"cpu-{pid}-02.started")

    def test_a_stop_waits_until_the_profile_is_whole(self):
        pid, folder = self.hooked("starts", "finishes")
        latency.stop_profile(pid, latency.start_profile(pid, folder))
        self.assertTrue((folder / f"cpu-{pid}-02.done").exists())

    def test_a_profile_that_is_never_finished_fails_the_run(self):
        pid, folder = self.hooked("starts")
        started = latency.start_profile(pid, folder)
        with self.assertRaises(RuntimeError) as failed:
            latency.stop_profile(pid, started, patience=1.0)
        self.assertIn(f"cpu-{pid}-02.out was not finished", str(failed.exception))


class WindUp(unittest.TestCase):
    def wound_up(self, measured, tui, stopped=True):
        folder = tempfile.mkdtemp(prefix="aml-test-")
        self.addCleanup(shutil.rmtree, folder, ignore_errors=True)
        out = Path(folder, "run.json")
        env = mock.Mock()
        env.close.side_effect = stopped if callable(stopped) else None
        env.close.return_value = stopped
        # wind_up takes the two signals over, here from the test runner.
        for number in (signal.SIGTERM, signal.SIGHUP):
            self.addCleanup(signal.signal, number, signal.getsignal(number))
        failure = None
        with contextlib.redirect_stdout(io.StringIO()):
            try:
                latency.wind_up({"scenarios": {}}, measured, tui, env, True, False, out)
            except (OSError, RuntimeError, SystemExit) as raised:
                failure = raised
        env.close.assert_called_once_with(keep=False)
        return json.loads(out.read_text(encoding="utf-8")), failure

    def test_a_run_that_measured_everything_and_came_down_is_finished(self):
        written, failure = self.wound_up(True, mock.Mock())
        self.assertIn("finished", written)
        self.assertIsNone(failure)

    def test_a_run_that_failed_is_written_without_being_finished(self):
        self.assertNotIn("finished", self.wound_up(False, mock.Mock())[0])

    def test_a_recording_that_does_not_close_leaves_the_run_unfinished_and_the_servers_stopped(self):
        tui = mock.Mock()
        tui.close.side_effect = OSError("No space left on device")
        written, failure = self.wound_up(True, tui)
        self.assertNotIn("finished", written)
        self.assertIsInstance(failure, OSError)

    def test_a_run_whose_server_was_not_seen_to_stop_is_written_unfinished_and_fails(self):
        written, failure = self.wound_up(True, mock.Mock(), stopped=False)
        self.assertNotIn("finished", written)
        self.assertIn("could not be seen to stop", str(failure))


    def test_a_kill_that_comes_during_the_takedown_does_not_cut_it_short(self):
        reached = []

        def killed_again(keep):
            os.kill(os.getpid(), signal.SIGTERM)
            reached.append(keep)
            return True

        # As main leaves it: a kill ends the run from wherever it is.
        signal.signal(signal.SIGTERM, lambda received, _frame: sys.exit(128 + received))
        written, failure = self.wound_up(True, mock.Mock(), stopped=killed_again)
        self.assertEqual(reached, [False], "the kill ended the takedown before every server had been stopped")
        self.assertIn("finished", written)
        self.assertEqual(failure.code, 128 + signal.SIGTERM)


@unittest.skipUnless(shutil.which("tmux"), "tmux is not installed")
class Killed(unittest.TestCase):
    """The driver itself, killed while a stand-in for the manager has a server up on the private socket."""

    def killed(self, *flags):
        folder = Path(tempfile.mkdtemp(prefix="aml-test-"))
        self.addCleanup(shutil.rmtree, folder, ignore_errors=True)
        told = shlex.quote(str(folder / "server"))
        # The setup's first command starts a server the way a spawn does, says where it is and does not return.
        stand_in = folder / "stand-in"
        stand_in.write_text("#!/bin/sh\n"
                            '[ "$1" = --version ] && exec echo stand-in\n'
                            "tmux -f /dev/null -L agentmgr new-session -d -s held 'sleep 600'\n"
                            f"tmux -L agentmgr display-message -p -t held '#{{pid}} #{{socket_path}}' > {told}.new\n"
                            f"mv {told}.new {told}\n"
                            "exec sleep 600\n", encoding="utf-8")
        stand_in.chmod(0o755)
        driver = subprocess.Popen([sys.executable, "-B", str(HERE / "latency.py"), "--binary", str(stand_in), "--scenarios", "idle",
                                   "--out", str(folder / "run.json"), *flags], stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        self.addCleanup(driver.communicate)
        self.addCleanup(driver.kill)
        deadline = time.monotonic() + 60
        while not (folder / "server").exists() and driver.poll() is None and time.monotonic() < deadline:
            time.sleep(0.05)
        self.assertTrue((folder / "server").exists(), "the stand-in never started its server")
        server, private = (folder / "server").read_text(encoding="utf-8").split()
        root = Path(private).parents[2]
        self.addCleanup(shutil.rmtree, root, ignore_errors=True)
        # Should the driver leave it up: by its own socket, and before the directory the socket is in goes.
        self.addCleanup(subprocess.run, ["tmux", "-S", private, "kill-server"], capture_output=True, check=False)
        self.assertEqual((root.parent, root.name[:4]), (Path("/tmp"), "aml-"))
        driver.send_signal(signal.SIGTERM)
        said, _ = driver.communicate(timeout=60)
        self.assertEqual(driver.returncode, 128 + signal.SIGTERM)
        self.assertTrue(gone(int(server)), "the private tmux server outlived the driver that was killed")
        self.assertNotIn("finished", json.loads((folder / "run.json").read_text(encoding="utf-8")))
        return root, said.decode()

    def test_a_driver_killed_while_it_sets_up_stops_its_server_and_removes_its_files(self):
        root, _ = self.killed()
        self.assertFalse(root.exists())

    def test_a_driver_killed_while_it_sets_up_stops_its_server_and_keeps_its_files_when_asked(self):
        root, said = self.killed("--keep")
        self.assertTrue((root / "h").is_dir(), "--keep did not keep the files of a run that was killed")
        self.assertIn(f"kept {root}", said)


if __name__ == "__main__":
    unittest.main()
