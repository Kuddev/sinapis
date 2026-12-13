from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch, MagicMock

import smoke


class SmokeTests(unittest.TestCase):
    def test_windows_uses_one_owned_daemon_and_preserves_both_entry_checks(self):
        with tempfile.TemporaryDirectory() as root:
            gui, cli = Path(root) / "sinapis.exe", Path(root) / "sinapisctl.exe"
            gui.touch()
            cli.touch()
            process = MagicMock()
            result = MagicMock(returncode=0, stdout="[]", stderr="")
            with patch.object(smoke.subprocess, "Popen", return_value=process) as start, patch.object(smoke.subprocess, "run", return_value=result) as run:
                smoke.smoke(gui)
            self.assertEqual(start.call_count, 1)
            args, options = start.call_args
            self.assertEqual(args[0][:2], [str(cli), "daemon"])
            data = args[0][-1]
            self.assertEqual(options["env"]["SINAPIS_DATA_DIR"], data)
            commands = [call.args[0] for call in run.call_args_list]
            self.assertEqual(commands, [[str(cli), "vm", "list", "--no-start", "--data-dir", data],
                                        [str(cli), "doctor"], [str(cli), "recipe", "list"],
                                        [str(gui), "doctor"], [str(gui), "recipe", "list"]])
            for call in run.call_args_list:
                self.assertEqual(call.kwargs["env"]["SINAPIS_DATA_DIR"], data)
            process.terminate.assert_called_once()
            process.wait.assert_called_once()

    def test_failure_retains_diagnostics_and_reaps_daemon(self):
        with tempfile.TemporaryDirectory() as root:
            exe = Path(root) / "sinapis"
            exe.touch()
            process = MagicMock()
            ready = MagicMock(returncode=0, stdout="[]", stderr="")
            failed = MagicMock(returncode=1, stdout="partial output", stderr="specific doctor failure")
            with patch.object(smoke.subprocess, "Popen", return_value=process), patch.object(smoke.subprocess, "run", side_effect=[ready, failed]):
                with self.assertRaisesRegex(RuntimeError, "specific doctor failure"):
                    smoke.smoke(exe)
            process.terminate.assert_called_once()
            process.wait.assert_called_once()


if __name__ == "__main__":
    unittest.main()
