import unittest
from unittest.mock import patch

from provision import provision


class ProvisionTest(unittest.TestCase):
    def setUp(self):
        self.stored = None
        self.creates = 0
        for mock in (
            patch.dict("os.environ", {"PERSONAL_OPENROUTER_API_KEY": "sk-or-test"}),
            patch("provision.item", side_effect=self.item),
            patch("builtins.print"),
        ):
            mock.start()
            self.addCleanup(mock.stop)

    def item(self, command, *args, data=None):
        if "--vault=Private" in args:
            self.assertEqual(command, "get")
            return {"fields": [
                {"label": "email", "value": "me@example.org"},
                {"label": "password", "value": "secret"},
                {"label": "SWT_TOKEN", "value": "stale"},
            ]}
        self.assertIn("--vault=Kubernetes", args)
        if command == "list":
            return [self.stored] if self.stored else []
        if command == "create":
            self.assertEqual(args[0], "-")
            self.creates += 1
            self.stored = data
        else:
            self.assertEqual(command, "get")
        return self.stored

    def test_concealed_login_only_and_idempotent(self):
        provision()
        provision()
        self.assertEqual(self.creates, 1)
        self.assertEqual({f["label"] for f in self.stored["fields"]}, {
            "SWT_SOUNDCORE_EMAIL", "SWT_SOUNDCORE_PASSWORD", "OPENROUTER_API_KEY",
        })
        self.assertTrue(all(f["type"] == "CONCEALED" for f in self.stored["fields"]))

    def test_refuse_to_overwrite(self):
        self.stored = {"title": "swt", "fields": []}
        with self.assertRaisesRegex(RuntimeError, "unchanged"):
            provision()
        self.assertEqual(self.creates, 0)
