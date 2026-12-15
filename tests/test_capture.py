"""Проверяем настоящий tar и age. Заменён только процесс GitLab в Docker."""
import io
import json
import subprocess
import tarfile
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import capture
import cli
from repository import ARCHIVE, validate


class LocalCapture(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        for name in ("staging", "config", "directory", "state"):
            (root / name).mkdir()
        self.root = root
        self.cfg = dict(staging=str(root / "staging"), config=str(root / "config"),
                        directory=str(root / "directory"), source="test", container="gitlab",
                        reserve_gib=1, skip_artifacts=False, exclude=[], metrics=str(root / "test.prom"))
        (root / "config" / "example").write_bytes(b"synthetic only")

    def test_refuse_before_capture(self):
        with patch("capture.capacity", return_value=(1, 2)), patch("capture.subprocess.run") as run:
            with self.assertRaises(RuntimeError):
                capture.capture(self.cfg)
            run.assert_not_called()

    def test_encrypted_configuration(self):
        key = subprocess.run(["age-keygen"], check=True, capture_output=True).stdout
        self.cfg["age_recipient"] = subprocess.check_output(["age-keygen", "-y"], input=key).decode().strip()
        original = subprocess.run

        def simulate(cmd, **kwargs):
            if cmd[0] != "docker":
                return original(cmd, **kwargs)
            tag = next(a for a in cmd if a.startswith("BACKUP=")).split("=")[1]
            with tarfile.open(self.root / "staging" / (tag + ARCHIVE), "w") as tar:
                for name in ["backup_information.yml", "db/database.sql.gz", "repositories/a", "artifacts.tar.gz"]:
                    entry = tarfile.TarInfo(name)
                    entry.size = 1
                    tar.addfile(entry, io.BytesIO(b"x"))

        with patch("capture.capacity", return_value=(10, 1)), patch("capture.subprocess.run", side_effect=simulate):
            capture.capture(self.cfg)
            capture.capture(self.cfg)
        folder, = capture.days(self.root / "directory")
        self.assertFalse(list((self.root / "staging").iterdir()))
        self.assertEqual(len(validate(folder)), 3)
        tarball = subprocess.check_output(["age", "-d", "-i", "-", folder / "config.tar.age"], input=key)
        with tarfile.open(fileobj=io.BytesIO(tarball)) as tar:
            self.assertEqual(tar.extractfile("./example").read(), b"synthetic only")

    def test_pending_metrics_preserve_age(self):
        state = self.root / "state"
        (state / "old.verified").write_text(json.dumps({"created": 123, "size": 12}))
        (self.root / "directory" / "20300102_test").mkdir()
        cli.metrics(self.cfg, state)
        result = Path(self.cfg["metrics"]).read_text()
        self.assertIn("grd_pending 1\n", result)
        self.assertIn("grd_last_verified_timestamp_seconds 123\n", result)
