import json
import os
import shutil
import sys
import unittest
from unittest.mock import patch

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import test_barrier  # noqa: E402,F401
import contours  # noqa: E402


class TokenSignIns(unittest.TestCase):
    """The collector reads how the probes on the tokens of claude accounts went
    where the executor writes them, a row an account, and nothing else."""

    def setUp(self):
        self.root = test_barrier.tmp_path(prefix="tokens-")
        self.addCleanup(shutil.rmtree, self.root, True)
        env = patch.dict(os.environ, {"XDG_RUNTIME_DIR": self.root})
        env.start()
        self.addCleanup(env.stop)
        self.base = os.path.join(self.root, "aacpanel-stream", "claude-tokens")

    def status(self, contour, account, body):
        os.makedirs(os.path.join(self.base, contour), exist_ok=True)
        with open(os.path.join(self.base, contour, account + ".json"), "w") as f:
            f.write(body if isinstance(body, str) else json.dumps(body))

    def test_a_row_an_account_as_the_executor_wrote_it(self):
        self.assertEqual(contours.token_sign_ins(), [], "with no statuses there are no rows")
        self.status("work", "night", {"at": 2000, "print": "0a1b2c3d", "signedIn": True})
        self.status("work", "lost", {"at": 2100, "signedIn": False, "error": "the token of the account is missing"})
        self.status("lab", "day", {"at": 1900, "print": "4e5f6a7b", "signedIn": False, "error": "401"})
        self.assertEqual(contours.token_sign_ins(), [
            {"profile": "lab", "account": "day", "signedIn": False, "at": 1900, "print": "4e5f6a7b", "error": "401"},
            {"profile": "work", "account": "lost", "signedIn": False, "at": 2100, "print": "",
             "error": "the token of the account is missing"},
            {"profile": "work", "account": "night", "signedIn": True, "at": 2000, "print": "0a1b2c3d", "error": ""},
        ])

    def test_what_is_no_status_is_left_out(self):
        self.status("work", "torn", "{not json")
        self.status("work", "unsaid", {"at": 2000, "print": "0a1b2c3d"})
        self.status(".hidden", "night", {"at": 2000, "signedIn": True})
        self.status("work", ".hidden", {"at": 2000, "signedIn": True})
        os.makedirs(os.path.join(self.base, "work", "dir.json"))
        with open(os.path.join(self.base, "work", "night.tmp"), "w") as f:
            f.write(json.dumps({"signedIn": True}))
        self.assertEqual(contours.token_sign_ins(), [])


if __name__ == "__main__":
    unittest.main()
