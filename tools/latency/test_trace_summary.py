import contextlib
import io
import json
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

import trace_summary


class Trace(unittest.TestCase):
    def test_a_window_counts_only_its_own_updates(self):
        with tempfile.TemporaryDirectory() as folder:
            trace = Path(folder, "trace.txt")
            trace.write_text("\n".join([
                "1000000000 tea.KeyMsg 2000000 1 1500000 false 4242",
                "1500000000 capture.FrameMsg 4000000 1 3500000 true 4242",
                "half a line",
                "9000000000 tea.KeyMsg 2000000 1 1500000 false 4242",
                # Another manager wrote to the same file at the same time.
                "1200000000 tea.KeyMsg 2000000 1 1500000 false 5151",
            ]) + "\n", encoding="utf-8")
            self.assertEqual(len(trace_summary.read_trace(trace)), 4)
            rows = trace_summary.read_trace(trace, 4242)
        self.assertEqual(len(rows), 3)
        report = "\n".join(trace_summary.window_report(rows, "keys_quiet", 0, 2_000_000_000))
        self.assertIn("== keys_quiet: 2.0s, 2 updates (1.0/s), 2 frames built", report)
        self.assertIn("FrameMsg", report)
        keys = "\n".join(trace_summary.key_report(rows, "keys_quiet", [(999_000_000, 1_510_000_000)]))
        self.assertIn("key 0: echo seen at +511.0 ms", keys)
        self.assertIn("send_to_first_FrameMsg_ms", keys)

    def test_an_update_already_running_when_the_key_is_written_counts_as_busy(self):
        # One Update from 1.000 s to 1.100 s; the key is written at 1.050 s and its echo seen at 1.120 s.
        rows = [(1_000_000_000, "FrameMsg", 100_000_000, 1, 90_000_000, True)]
        keys = "\n".join(trace_summary.key_report(rows, "keys_quiet", [(1_050_000_000, 1_120_000_000)]))
        self.assertRegex(keys, r"update_busy_ms +p50 +50\.00 ")

    def test_what_begins_after_the_echo_is_not_counted_against_the_key(self):
        # Key written at 1.000 s and echoed at 1.100 s. One frame is built inside that; another begins half a millisecond after the echo.
        rows = [(1_010_000_000, "FrameMsg", 20_000_000, 1, 15_000_000, True),
                (1_100_500_000, "FrameMsg", 20_000_000, 1, 15_000_000, True)]
        keys = "\n".join(trace_summary.key_report(rows, "keys_quiet", [(1_000_000_000, 1_100_000_000)]))
        self.assertRegex(keys, r"frames +p50 +1\.00 ")
        self.assertRegex(keys, r"FrameMsg_count +p50 +1\.00 ")
        self.assertRegex(keys, r"last_FrameMsg_end_to_echo_ms +p50 +70\.00 ")
        # The timeline still shows it, for reading.
        self.assertIn("+ 100.50 ms", keys)

    def test_a_key_with_no_frame_counts_as_zero_frames(self):
        # One key sees a FrameMsg and the other none, so the median count is one half.
        rows = [(1_010_000_000, "FrameMsg", 20_000_000, 1, 15_000_000, True)]
        keys = "\n".join(trace_summary.key_report(rows, "keys_quiet", [(1_000_000_000, 1_100_000_000), (2_000_000_000, 2_100_000_000)]))
        self.assertRegex(keys, r"FrameMsg_count +p50 +0\.50 ")
        self.assertRegex(keys, r"send_to_first_FrameMsg_ms +p50 +10\.00 ")

    def test_only_the_part_of_an_update_inside_the_window_is_time_in_it(self):
        # A 100 ms window from 1.000 s. One Update began 20 ms before it and ran 40 ms; another began 90 ms in and ran 40 ms.
        rows = [(980_000_000, "KeyMsg", 40_000_000, 0, 0, False), (1_090_000_000, "FrameMsg", 40_000_000, 1, 30_000_000, True)]
        report = "\n".join(trace_summary.window_report(rows, "w", 1_000_000_000, 1_100_000_000))
        self.assertIn("1 updates (10.0/s), 1 frames built (10.0/s), update time 30 ms = 30.0% of wall", report)
        self.assertRegex(report, r"KeyMsg +0 +0\.0 +20 +0\.00 ")
        self.assertRegex(report, r"FrameMsg +1 +10\.0 +10 +40\.00 ")

    def test_keys_in_flight_together_are_matched_to_their_own_update(self):
        # Key 0 is written at 1.000 s and handled at 1.050 s; key 1 is written at 1.030 s, before key 0's echo, and handled at 1.080 s.
        rows = [(1_050_000_000, "KeyMsg", 1_000_000, 0, 0, False), (1_080_000_000, "KeyMsg", 1_000_000, 0, 0, False),
                (1_100_000_000, "FrameMsg", 5_000_000, 1, 4_000_000, True)]
        keys = "\n".join(trace_summary.key_report(rows, "keys_burst", [(1_000_000_000, 1_110_000_000), (1_030_000_000, 1_130_000_000)]))
        self.assertRegex(keys, r"key_to_update_ms +p50 +50\.00 +p90 +50\.00 +max +50\.00")
        self.assertIn("1 of 2 keys were written before the previous key's echo was seen", keys)
        # The one frame is inside both keys' intervals and counts for each.
        self.assertRegex(keys, r"frames +p50 +1\.00 ")

    def test_a_key_message_that_began_after_the_echo_is_not_the_keys_own_time(self):
        rows = [(1_100_500_000, "KeyMsg", 1_000_000, 0, 0, False)]
        keys = "\n".join(trace_summary.key_report(rows, "keys_quiet", [(1_000_000_000, 1_100_000_000)]))
        self.assertNotIn("key_to_update_ms", keys)
        self.assertIn("+ 100.50 ms", keys)

    def test_a_window_with_no_frame_says_so(self):
        rows = [(1_000_000_000, "TickMsg", 1_000_000, 0, 0, False)]
        report = "\n".join(trace_summary.window_report(rows, "idle", 0, 2_000_000_000))
        self.assertIn("no frame built", report)

    def test_the_command_reports_each_window_and_the_keys_asked_for(self):
        with tempfile.TemporaryDirectory() as folder:
            trace = Path(folder, "trace.txt")
            trace.write_text("1000000000 tea.KeyMsg 2000000 1 1500000 false 4242\n1500000000 capture.FrameMsg 4000000 1 3500000 true 4242\n"
                             "1600000000 tea.KeyMsg 2000000 1 1500000 false 5151\n", encoding="utf-8")
            outcome = Path(folder, "result.json")
            outcome.write_text(json.dumps({"pids": {"manager": 4242}, "marks": [["keys_quiet", 0, 2_000_000_000]],
                                           "scenarios": {"keys_quiet": {"sent": [[999_000_000, 1_510_000_000]]}}}), encoding="utf-8")
            printed = io.StringIO()
            argv = ["trace_summary.py", str(trace), str(outcome), "--keys", "keys_quiet"]
            with mock.patch.object(sys, "argv", argv), contextlib.redirect_stdout(printed):
                trace_summary.main()
        self.assertIn("== keys_quiet: 2.0s, 2 updates", printed.getvalue())
        self.assertIn("key 0: echo seen at +511.0 ms", printed.getvalue())

    def test_a_typing_window_the_result_lacks_is_refused_and_the_available_ones_named(self):
        with tempfile.TemporaryDirectory() as folder:
            Path(folder, "trace.txt").write_text("", encoding="utf-8")
            Path(folder, "result.json").write_text(json.dumps({"pids": {"manager": 1}, "scenarios": {
                "keys_self": {"sent": []}, "idle_list_cpu": {"manager": 1.0}}}), encoding="utf-8")
            for asked in ("keys_quiet", "idle_list_cpu"):
                argv = ["trace_summary.py", str(Path(folder, "trace.txt")), str(Path(folder, "result.json")), "--keys", asked]
                with mock.patch.object(sys, "argv", argv), contextlib.redirect_stdout(io.StringIO()), self.assertRaises(SystemExit) as stopped:
                    trace_summary.main()
                self.assertIn(f"no typing window {asked}; its typing windows are: keys_self", str(stopped.exception))
            argv = ["trace_summary.py", str(Path(folder, "trace.txt")), str(Path(folder, "result.json")), "--keys", "keys_self"]
            with mock.patch.object(sys, "argv", argv), contextlib.redirect_stdout(io.StringIO()):
                trace_summary.main()

    def test_a_result_with_no_manager_is_refused(self):
        with tempfile.TemporaryDirectory() as folder:
            Path(folder, "trace.txt").write_text("", encoding="utf-8")
            Path(folder, "result.json").write_text(json.dumps({"scenarios": {}}), encoding="utf-8")
            argv = ["trace_summary.py", str(Path(folder, "trace.txt")), str(Path(folder, "result.json"))]
            with mock.patch.object(sys, "argv", argv), self.assertRaises(SystemExit) as stopped:
                trace_summary.main()
        self.assertIn("ended before its manager started", str(stopped.exception))


if __name__ == "__main__":
    unittest.main()
