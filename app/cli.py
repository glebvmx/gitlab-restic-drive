import argparse
from contextlib import contextmanager
import fcntl
import json
import os
import resource
import sys
import tomllib
from pathlib import Path

from access import Vault, authorize, connect
from capture import capacity, capture, days, prune
from repository import DAY, atomic, digest, require


def metrics(cfg, state):
    records = [json.loads(p.read_text()) for p in state.glob("*.verified")]
    values = {"last_verified_timestamp_seconds": max((r["created"] for r in records), default=0),
              "verified_bytes": max(records, key=lambda r: r["created"])["size"] if records else 0}
    for action in ("capture", "sync", "access"):
        result = state / (action + ".result")
        if result.exists():
            values[action + "_success"] = int(result.read_text())
    try:
        headroom, reserve = capacity(cfg)
        values.update(headroom_bytes=headroom, reserve_bytes=reserve, probe_success=1)
        values["pending"] = sum(not (state / (p.name + ".verified")).exists()
                                for p in days(Path(cfg["directory"])))
    except OSError:
        values["probe_success"] = 0
    output = "".join(f"grd_{k} {v}\n" for k, v in values.items())
    target = Path(cfg["metrics"])
    atomic(target, output.encode())
    target.chmod(0o644)


@contextmanager
def result_of(state, action):
    marker = state / (action + ".result")
    try:
        yield
    except BaseException:
        atomic(marker, b"0")
        raise
    else:
        atomic(marker, b"1")


def execute(cfg, args):
    backup = cfg["backup"]
    state, directory = map(Path, (backup["state"], backup["directory"]))
    require(state.is_absolute() and directory.is_absolute() and (directory.is_dir() or args.command == "metrics")
            and not state.is_symlink() and not directory.is_symlink(), "Проверьте каталоги")
    state.mkdir(mode=0o700, parents=True, exist_ok=True)
    require(not state.stat().st_mode & 0o077 and state.stat().st_uid == os.geteuid(),
            "Каталог состояния должен быть приватным")
    if args.command == "metrics":
        return metrics(backup, state)
    with (state / "operation.lock").open("ab") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        if args.command == "capture":
            with result_of(state, "capture"):
                capture(backup)
            return
        if args.command == "authorize":
            print("Версия записи Vault", authorize(cfg, state, Vault(cfg, writer=True)))
            return
        with result_of(state, "access"):
            _, data = Vault(cfg).read()
            repo = connect(cfg, state, data)
            if args.command == "init":
                repo.run("init")
            repo.run("cat", "config")
        if args.command == "check":
            repo.run("check")
        if args.command == "restore":
            require(DAY.fullmatch(args.day), "Укажите ID архива")
            receipt = json.loads((state / (args.day + ".verified")).read_text())
            repo.restore(receipt, Path(args.output))
        if args.command == "sync":
            with result_of(state, "sync"):
                sync(repo, backup, directory, state, cfg["drive"]["repository"])


def sync(repo, backup, directory, state, folder):
    for root in days(directory):
        receipt = state / (root.name + ".verified")
        if receipt.exists():
            old = json.loads(receipt.read_text())
            require(old["source"] == backup["source"] and old["folder"] == folder
                    and old["manifest"] == digest(root / "SHA256SUMS"), "Изменился проверенный набор")
            continue
        result = repo.backup(root, backup["source"])
        print(root.name, "SHA-256 OK", result["size"], "байт")
    prune(directory, state, backup["keep"], folder, backup["source"])


def main():
    os.umask(0o077)
    resource.setrlimit(resource.RLIMIT_CORE, (0, 0))
    parser = argparse.ArgumentParser()
    parser.add_argument("--config", default="/etc/gitlab-restic-drive/config.toml")
    sub = parser.add_subparsers(dest="command", required=True)
    for name in ("authorize", "init", "capture", "sync", "check", "metrics"):
        sub.add_parser(name)
    restore = sub.add_parser("restore")
    restore.add_argument("day")
    restore.add_argument("output")
    args = parser.parse_args()
    try:
        with open(args.config, "rb") as f:
            execute(tomllib.load(f), args)
        print(args.command, "OK")
    except Exception as exc:
        reason = str(exc) if type(exc) is RuntimeError else type(exc).__name__
        sys.exit(f"{args.command} завершилась с ошибкой: {reason}")


if __name__ == "__main__":
    main()
