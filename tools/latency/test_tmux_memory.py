import contextlib
import io
import os
import shutil
import signal
import subprocess
import sys
import tempfile
import time
import unittest
from pathlib import Path
from unittest import mock

import tmux_memory


@unittest.skipUnless(shutil.which("tmux"), "tmux is not installed")
class Probe(unittest.TestCase):
    """The cases against a real tmux server on a socket of its own."""

    def setUp(self):
        self.server = tmux_memory.Server(stream=False)
        self.addCleanup(self.server.close)

    def test_the_server_it_started_is_the_one_it_measures(self):
        self.assertGreater(tmux_memory.mem_kb(self.server.pid), 0)
        self.assertIn("leak", self.server.tmux("list-sessions", "-F", "#{session_name}"))

    def test_a_case_is_counted_by_the_steps_it_took(self):
        # A step of the attach case is a whole client, a twentieth as many as requests.
        self.assertEqual(tmux_memory.control_attach_detach(self.server, None, 40), 2)
        # Fewer requests than one step still takes one, never none to divide by.
        self.assertEqual(tmux_memory.control_attach_detach(self.server, None, 10), 1)
        self.assertEqual(tmux_memory.forked_capture(self.server, None, 3), 3)
        self.assertEqual(tmux_memory.forked_capture_list(self.server, None, 20), 16)
        self.assertEqual(tmux_memory.idle(self.server, None, 4), 4)

    def test_a_control_client_reads_whole_reply_blocks(self):
        control = tmux_memory.Control(self.server)
        self.addCleanup(control.close)
        self.assertGreater(control.command("capture-pane -p -e -t leak:0.0"), 0)
        self.assertEqual(tmux_memory.control_capture_and_state(self.server, control, 5), 4)
        # A command tmux refuses ends its block with %error: a failure, and the end of that block all the same.
        with self.assertRaisesRegex(RuntimeError, "unknown command: no-such-command"):
            control.command("no-such-command")
        self.assertGreater(control.command("capture-pane -p -e -t leak:0.0"), 0)


@unittest.skipUnless(shutil.which("tmux"), "tmux is not installed")
class Checkout(unittest.TestCase):
    def test_the_fake_agent_starts_from_a_checkout_whose_path_needs_quoting(self):
        folder = tempfile.mkdtemp(prefix="aml-test-")
        self.addCleanup(shutil.rmtree, folder, ignore_errors=True)
        awkward = Path(folder, "it's a checkout")
        awkward.mkdir()
        shutil.copy(Path(tmux_memory.HERE, "fake_agent.py"), awkward)
        with mock.patch.object(tmux_memory, "HERE", awkward):
            server = tmux_memory.Server(stream=False)
        self.addCleanup(server.close)
        self.assertIn("PANE=leak=", server.tmux("capture-pane", "-p", "-t", "leak:0.0"))

    def test_a_server_that_fails_to_start_takes_its_folder_with_it(self):
        made = []
        real = tempfile.mkdtemp

        def recorded(**kwargs):
            made.append(real(**kwargs))
            return made[-1]

        naps = iter([KeyboardInterrupt])
        pause = time.sleep

        def interrupted_once(seconds):
            # The start's own wait is interrupted; the waits of the rollback that follows are real.
            for interrupt in naps:
                raise interrupt
            pause(seconds)

        with mock.patch.object(tmux_memory.tempfile, "mkdtemp", side_effect=recorded), \
                mock.patch.object(tmux_memory.time, "sleep", side_effect=interrupted_once), \
                self.assertRaises(KeyboardInterrupt):
            tmux_memory.Server(stream=False)
        for root in made:
            self.addCleanup(shutil.rmtree, root, ignore_errors=True)
        self.assertEqual([root for root in made if Path(root).exists()], [], "an interrupted start left its folder behind")


class Rollback(unittest.TestCase):
    """A start that fails before there is a server, which needs no tmux to show."""

    def failed_start(self, error):
        made = []
        real = tempfile.mkdtemp

        def recorded(**kwargs):
            made.append(real(**kwargs))
            return made[-1]

        with mock.patch.object(tmux_memory.tempfile, "mkdtemp", side_effect=recorded), self.assertRaises(error):
            tmux_memory.Server(stream=False)
        for root in made:
            self.addCleanup(shutil.rmtree, root, ignore_errors=True)
        self.assertEqual(len(made), 1)
        return Path(made[0])

    def test_a_socket_folder_that_cannot_be_made_takes_the_run_folder_with_it(self):
        empty = tempfile.mkdtemp(prefix="aml-test-")
        self.addCleanup(shutil.rmtree, empty, ignore_errors=True)
        # Without tmux to run, the error to see is still the one that stopped the start.
        with mock.patch.object(tmux_memory.Path, "mkdir", side_effect=PermissionError("denied")), \
                mock.patch.dict(tmux_memory.os.environ, PATH=empty):
            root = self.failed_start(PermissionError)
        self.assertFalse(root.exists(), "a start that could not make its socket folder left its run folder behind")

    def test_a_machine_without_tmux_takes_the_run_folder_with_it(self):
        empty = tempfile.mkdtemp(prefix="aml-test-")
        self.addCleanup(shutil.rmtree, empty, ignore_errors=True)
        with mock.patch.dict(tmux_memory.os.environ, PATH=empty):
            root = self.failed_start(FileNotFoundError)
        self.assertFalse(root.exists(), "a start that found no tmux left its run folder behind")

    def test_an_unset_path_stops_the_start_before_a_run_folder_is_made(self):
        environment = {name: value for name, value in os.environ.items() if name != "PATH"}
        with mock.patch.dict(tmux_memory.os.environ, environment, clear=True), \
                mock.patch.object(tmux_memory.tempfile, "mkdtemp") as made, self.assertRaises(KeyError):
            tmux_memory.Server(stream=False)
        made.assert_not_called()

    def stopped_server(self):
        """A Server of which close() is all there is: a socket in a folder of its own, and no tmux to ask."""
        server = tmux_memory.Server.__new__(tmux_memory.Server)
        server.root = Path(tempfile.mkdtemp(prefix="aml-test-"))
        self.addCleanup(shutil.rmtree, server.root, ignore_errors=True)
        server.sock = str(server.root / "leak")
        Path(server.sock).write_text("", encoding="ascii")
        server.env = {"PATH": str(server.root)}
        return server

    def test_a_close_that_cannot_run_tmux_says_so_and_keeps_the_folder_with_the_socket(self):
        server = self.stopped_server()
        with self.assertRaises(FileNotFoundError):
            server.close()
        self.assertTrue(Path(server.sock).exists())

    def test_a_server_that_still_answers_after_kill_server_keeps_its_folder(self):
        server = self.stopped_server()
        asked = []

        def tmux(*argv, **_):
            asked.append(argv[0])
            return "leak: 1 windows\n" if argv[0] == "list-sessions" else ""

        with mock.patch.object(server, "tmux", side_effect=tmux), mock.patch.object(tmux_memory, "STOP_WAIT", 0.2), \
                self.assertRaisesRegex(RuntimeError, "still running"):
            server.close()
        # Asked again and again until the wait is over, never taken at its first word.
        self.assertEqual(asked[:2], ["kill-server", "list-sessions"])
        self.assertEqual(set(asked[1:]), {"list-sessions"})
        self.assertGreater(len(asked), 2)
        self.assertTrue(server.root.exists())

    def test_a_server_that_answers_once_more_while_it_stops_is_waited_for(self):
        server = self.stopped_server()
        answers = iter(["", "leak: 1 windows\n", ""])
        with mock.patch.object(server, "tmux", side_effect=lambda *argv, **_: next(answers)):
            server.close()
        self.assertFalse(server.root.exists())

    def test_a_server_that_stops_answering_does_not_hold_the_close_for_ever(self):
        server = self.stopped_server()
        hung = subprocess.TimeoutExpired("tmux", 5)
        with mock.patch.object(server, "tmux", side_effect=hung) as asked, self.assertRaises(subprocess.TimeoutExpired):
            server.close()
        self.assertEqual(asked.call_args.kwargs["timeout"], tmux_memory.STOP_WAIT)
        self.assertTrue(server.root.exists())

    def test_a_failed_stop_during_a_rollback_is_told_of_and_the_start_error_is_the_one_raised(self):
        made = []
        real = tempfile.mkdtemp

        def recorded(**kwargs):
            made.append(real(**kwargs))
            self.addCleanup(shutil.rmtree, made[-1], ignore_errors=True)
            return made[-1]

        shown = io.StringIO()
        with mock.patch.object(tmux_memory.tempfile, "mkdtemp", side_effect=recorded), \
                mock.patch.object(tmux_memory.Path, "mkdir", side_effect=PermissionError("denied")), \
                mock.patch.object(tmux_memory.Server, "close", side_effect=RuntimeError("still running")), \
                contextlib.redirect_stderr(shown), self.assertRaises(PermissionError):
            tmux_memory.Server(stream=False)
        self.assertIn("still running", shown.getvalue())


class Shutdown(unittest.TestCase):
    """What the run does when it ends or is told to end, with no tmux needed."""

    def test_a_client_with_output_still_to_read_is_waited_for_while_it_is_read(self):
        control = tmux_memory.Control.__new__(tmux_memory.Control)
        # More than a pipe holds, written once stdin is closed, as tmux does with notifications it has queued.
        control.proc = subprocess.Popen([sys.executable, "-c", "import sys; sys.stdin.read(); sys.stdout.write('x' * 1000000)"],
                                        stdin=subprocess.PIPE, stdout=subprocess.PIPE)
        control.close()
        self.assertEqual(control.proc.returncode, 0)

    def test_a_client_that_does_not_stop_is_killed_and_reaped_and_the_timeout_is_raised(self):
        control = tmux_memory.Control.__new__(tmux_memory.Control)
        control.proc = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"], stdin=subprocess.PIPE, stdout=subprocess.PIPE)
        self.addCleanup(control.proc.kill)
        with mock.patch.object(tmux_memory, "STOP_WAIT", 0.3), self.assertRaises(subprocess.TimeoutExpired):
            control.close()
        self.assertEqual(control.proc.returncode, -signal.SIGKILL)

    def test_the_server_is_closed_when_the_client_cannot_be_closed_for_a_termination(self):
        server = mock.Mock()
        control = mock.Mock(**{"close.side_effect": SystemExit(143)})
        cases = {"control fake": lambda *_: 1}
        argv = ["tmux_memory.py", "--only", "fake", "--rounds", "1", "--repeat", "1"]
        with mock.patch.object(sys, "argv", argv), mock.patch.dict(tmux_memory.CASES, cases, clear=True), \
                mock.patch.object(tmux_memory, "Server", return_value=server), mock.patch.object(tmux_memory, "Control", return_value=control), \
                mock.patch.object(tmux_memory, "mem_kb", return_value=0), mock.patch.object(tmux_memory.time, "sleep"), \
                mock.patch.object(tmux_memory.signal, "signal"), mock.patch.object(tmux_memory.subprocess, "run"), \
                contextlib.redirect_stdout(io.StringIO()), self.assertRaises(SystemExit):
            tmux_memory.main()
        server.close.assert_called_once_with()

    def test_a_count_below_one_is_refused_before_a_server_is_started(self):
        for flags in (["--rounds", "0"], ["--repeat", "0"], ["--rounds", "-5"]):
            argv = ["tmux_memory.py", "--only", "idle", *flags]
            with self.subTest(flags=flags), mock.patch.object(sys, "argv", argv), mock.patch.object(tmux_memory, "Server") as server, \
                    contextlib.redirect_stderr(io.StringIO()) as shown, self.assertRaises(SystemExit) as exit_:
                tmux_memory.main()
            self.assertEqual(exit_.exception.code, 2)
            self.assertIn("at least 1", shown.getvalue())
            server.assert_not_called()


@unittest.skipUnless(shutil.which("tmux"), "tmux is not installed")
class Table(unittest.TestCase):
    def test_a_row_reports_growth_per_thousand_and_the_steps_it_was_divided_by(self):
        for number in (signal.SIGTERM, signal.SIGHUP):
            self.addCleanup(signal.signal, number, signal.getsignal(number))
        printed = io.StringIO()
        argv = ["tmux_memory.py", "--only", "attach", "--rounds", "20", "--repeat", "1"]
        with mock.patch.object(sys, "argv", argv), contextlib.redirect_stdout(printed):
            tmux_memory.main()
        header, row = printed.getvalue().splitlines()[1:]
        self.assertTrue(header.endswith("kB per 1000   steps per run"), header)
        self.assertTrue(row.startswith("control attach, capture, detach"), row)
        # Twenty requests are one whole client for this case.
        self.assertEqual(row.split()[-1], "1")


if __name__ == "__main__":
    unittest.main()
