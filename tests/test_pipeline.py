import json
import os
import tarfile
import tempfile
import unittest
from pathlib import Path
from unittest.mock import Mock, patch

import access
from capture import prune, verify_native
from demo import fixture
from repository import Repo, names, validate


class Pipeline(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.path = Path(temp.name)
        self.state = self.path / "state"
        self.repo = Repo(self.state, "fixture", "demo_parent", "demo_repo", demo_port=15000)
        self.root = fixture(self.path, 1)

    def test_changed_archive(self):
        (self.root / names(self.root)[0]).write_bytes(b"broken")
        with self.assertRaises(RuntimeError):
            self.repo.backup(self.root, "test")
        self.assertFalse(list(self.state.glob("*.verified")))

    def test_symlink(self):
        f = self.root / "config.tar.age"
        f.rename(self.path / "old")
        f.symlink_to(self.path / "old")
        with self.assertRaises(RuntimeError):
            validate(self.root)

    def test_manifest_duplicate(self):
        f = self.root / "SHA256SUMS"
        f.write_text(f.read_text() * 2)
        with self.assertRaises(RuntimeError):
            validate(self.root)

    def test_ambiguous(self):
        self.repo.snapshots = Mock(return_value=[{}, {}])
        with self.assertRaises(RuntimeError):
            self.repo.backup(self.root, "test")

    def test_missing_components(self):
        with self.assertRaises(RuntimeError):
            verify_native(self.root / names(self.root)[0], False)

    def test_remote_corruption(self):
        self.repo.snapshots = Mock(return_value=[dict(paths=[str(self.root / n) for n in names(self.root)],
                                                       hostname="test", id="0"*64)])
        self.repo.stream = Mock(return_value="f"*64)
        with self.assertRaises(RuntimeError):
            self.repo.backup(self.root, "test")
        self.assertFalse(list(self.state.glob("*.verified")))

    def test_only_verified_pruned(self):
        for n in range(2, 6):
            p = fixture(self.path, n)
            item = dict(folder="demo_repo", source="test", checks=validate(p))
            (self.state / (p.name + ".verified")).write_text(json.dumps(item))
        prune(self.path, self.state, 3, "demo_repo", "test")
        self.assertTrue(self.root.exists())
        self.assertFalse((self.path / "20300102_demo").exists())
        self.assertEqual(len(list(self.path.glob("*_demo"))), 4)

    def test_no_secret_in_args(self):
        self.assertNotIn(self.repo.env["RESTIC_PASSWORD"], self.repo.args)

    @patch("access.connect")
    @patch("access.consent")
    def test_oauth_failed_restore_preserves_version(self, consent, connect):
        vault = Mock()
        vault.read.return_value = (7, dict(repository_password="fixture", client={}, refresh_token="old"))
        connect.return_value.run.side_effect = RuntimeError()
        with self.assertRaises(RuntimeError):
            access.authorize({}, self.state, vault)
        vault.write.assert_not_called()

    def test_cas(self):
        vault = access.Vault.__new__(access.Vault)
        vault.call = Mock(return_value={"version": 3})
        vault.read = Mock(return_value=(3, {"example": True}))
        vault.write(2, {"example": True})
        vault.call.assert_called_once_with({"options": {"cas": 2}, "data": {"example": True}})
        vault.read.return_value = (4, {})
        with self.assertRaises(RuntimeError):
            vault.write(2, {"example": True})
