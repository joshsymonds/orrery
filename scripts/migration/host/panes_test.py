"""Exercise only a private tmux server with a disposable socket."""

from pathlib import Path
import subprocess
import tempfile
import unittest

import panes


class Transfer(unittest.TestCase):
    def test_tmux(self):
        with tempfile.TemporaryDirectory(dir="/tmp") as temp:
            socket = Path(temp) / "server"

            def tmux(*args):
                return subprocess.check_output(["tmux", "-f", "/dev/null", "-S", str(socket), *args])

            tmux("new-session", "-d", "sleep 60")
            try:
                tmux("set-option", "@orrery_dir", "/a project")
                tmux("set-option", "-p", "@orrery_id", "stable")
                tmux("set-option", "-p", "@orrery_summary", "#{pane_id} 雪 \\;")
                tmux("set-option", "-p", "@other", "keep")
                tmux("set-option", "-p", "@vada_id", "conflict")
                with self.assertRaisesRegex(ValueError, "conflicting"):
                    panes.move(socket, "stage")
                tmux("set-option", "-pu", "@vada_id")
                with self.assertRaisesRegex(ValueError, "stage"):
                    panes.move(socket, "retire")
                original = tmux("show-options", "-p")
                panes.move(socket, "plan")
                panes.move(socket, "stage")
                with self.assertRaisesRegex(ValueError, "destination options"):
                    panes.move(socket, "plan")
                panes.move(socket, "rollback")
                self.assertEqual(original, tmux("show-options", "-p"))
                for action in ["stage", "stage", "retire", "retire"]:
                    panes.move(socket, action)
                self.assertEqual(tmux("show-options", "-v", "@vada_dir"), b"/a project\n")
                self.assertEqual(tmux("show-options", "-pv", "@vada_id"), b"stable\n")
                self.assertEqual(tmux("show-options", "-pv", "@vada_summary"), "#{pane_id} 雪 ;\n".encode())
                self.assertEqual(tmux("show-options", "-pv", "@other"), b"keep\n")
                for scope in ([], ["-p"]):
                    self.assertNotIn(b"@orrery_", tmux("show-options", *scope))
            finally:
                tmux("kill-server")


if __name__ == "__main__":
    unittest.main()
