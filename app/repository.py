"""Общий путь записи и проверки для демо и рабочей службы."""
import hashlib
import json
import os
import re
import subprocess
import tempfile
import time
from pathlib import Path

DAY = re.compile(r"[0-9]{8}_[a-zA-Z0-9_-]{1,80}")
ARCHIVE = "_gitlab_backup.tar"
EXCLUDED = "upstream-excluded"


def require(ok, reason):
    if not ok:
        raise RuntimeError(reason)


def atomic(path, payload):
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as target:
        tmp = Path(target.name)
        try:
            target.write(payload)
            target.flush()
            os.fsync(target.fileno())
            tmp.replace(path)
            fd = os.open(path.parent, os.O_DIRECTORY)
            try:
                os.fsync(fd)
            finally:
                os.close(fd)
        finally:
            tmp.unlink(missing_ok=True)


def digest(path):
    require(path.is_file() and not path.is_symlink(), "Неверный тип файла")
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def names(root):
    return (root.name + ARCHIVE, EXCLUDED)


def validate(root):
    require(DAY.fullmatch(root.name) and root.is_dir() and not root.is_symlink(), "Неверный каталог")
    manifest = root / "SHA256SUMS"
    require(manifest.is_file() and not manifest.is_symlink() and manifest.stat().st_size < 4096,
            "Неверный манифест")
    checks = {}
    for line in manifest.read_text().splitlines():
        item = re.fullmatch(r"([a-f0-9]{64})  ([a-zA-Z0-9_.-]+)", line)
        require(item and item[2] not in checks, "Повреждён манифест")
        checks[item[2]] = item[1]
    require(set(checks) == {*names(root), "config.tar.age"}, "Неполный манифест")
    require(all(digest(root / f) == sha for f, sha in checks.items()), "Локальный SHA-256 не совпал")
    return checks


class Repo:
    def __init__(self, state, password, parent, folder, *, oauth=None, demo_port=None):
        require(bool(password) and bool(oauth) != bool(demo_port), "Неверный режим")
        self.state = state
        state.mkdir(parents=True, mode=0o700, exist_ok=True)
        self.env = dict(PATH="/usr/local/bin:/usr/bin:/bin", HOME="/nonexistent", LANG="C.UTF-8",
                        RESTIC_PASSWORD=password, GRD_PARENT_ID=parent, GRD_REPO_ID=folder,
                        GRD_INTENTS=str(state / "intents"))
        if demo_port:
            self.env["GRD_DEMO_PORT"] = str(demo_port)
        else:
            self.env["GRD_OAUTH"] = json.dumps(oauth)
        self.args = ["restic", "--repo", "rclone:gdrive:restic", "--no-cache",
                     "-o", "rclone.program=restic-drive", "-o", "rclone.args=serve",
                     "-o", "rclone.connections=5"]

    def run(self, *args):
        result = subprocess.run(self.args + list(args), env=self.env, stdin=subprocess.DEVNULL,
                                stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        require(result.returncode == 0, f"Сбой restic {args[0]}, код {result.returncode}")
        return result.stdout

    def snapshots(self, tag):
        return json.loads(self.run("snapshots", "--json", "--tag", tag))

    def stream(self, snapshot, path, target=None):
        with subprocess.Popen(self.args + ["dump", snapshot, str(path)], stdout=subprocess.PIPE,
                              stderr=subprocess.DEVNULL, stdin=subprocess.DEVNULL,
                              env=dict(self.env, GRD_READAHEAD="1")) as proc:
            sha = hashlib.sha256()
            while block := proc.stdout.read(1 << 20):
                sha.update(block)
                if target is not None:
                    target.write(block)
            require(proc.wait() == 0, "Ошибка восстановления архива")
        return sha.hexdigest()

    def backup(self, root, source):
        checks = validate(root)
        files = [str(root / f) for f in names(root)]
        receipt = self.state / (root.name + ".verified")
        if receipt.exists():
            result = json.loads(receipt.read_text())
            require(result["checks"] == checks and result["source"] == source
                    and result["folder"] == self.env["GRD_REPO_ID"], "Изменился проверенный набор")
            return result
        tag = "gitlab-" + root.name
        snapshots = self.snapshots(tag)
        if not snapshots:
            self.run("backup", "--host", source, "--tag", tag, "--", *files)
            snapshots = self.snapshots(tag)
        require(len(snapshots) == 1 and set(snapshots[0]["paths"]) == set(files)
                and snapshots[0]["hostname"] == source, "Неоднозначный снимок")
        sid = snapshots[0]["id"]
        for name in names(root):
            require(self.stream(sid, root / name) == checks[name], "SHA-256 на Drive не совпал")
        result = dict(snapshot=sid, manifest=digest(root / "SHA256SUMS"), checks=checks, source=source, folder=self.env["GRD_REPO_ID"],
                      size=(root / names(root)[0]).stat().st_size,
                      created=int((root / "SHA256SUMS").stat().st_mtime), verified=int(time.time()))
        atomic(receipt, json.dumps(result).encode())
        return result

    def restore(self, receipt, destination):
        require(destination.is_absolute() and not destination.exists(), "Нужен новый абсолютный путь")
        sid = receipt["snapshot"]
        require(re.fullmatch("[a-f0-9]{64}", sid), "Неверный ID")
        snaps = json.loads(self.run("snapshots", "--json", sid))
        require(len(snaps) == 1 and snaps[0]["id"] == sid, "Нет снимка")
        path, = [Path(p) for p in snaps[0]["paths"] if p.endswith(ARCHIVE)]
        with tempfile.NamedTemporaryFile(dir=destination.parent, delete=False) as f:
            tmp = Path(f.name)
            try:
                require(self.stream(sid, path, f) == receipt["checks"][path.name], "Сбой сверки архива")
                f.flush()
                os.fsync(f.fileno())
                os.link(tmp, destination)
            finally:
                tmp.unlink(missing_ok=True)
