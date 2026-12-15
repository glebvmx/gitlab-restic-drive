"""Локальная копия GitLab в Docker. Конфигурация шифруется отдельно."""
import datetime
import json
import os
import re
import shutil
import subprocess
import tarfile
from pathlib import Path

from repository import ARCHIVE, DAY, EXCLUDED, atomic, digest, names, require, validate


def days(directory):
    return sorted(p for p in directory.iterdir() if DAY.fullmatch(p.name)
                  and p.is_dir() and not p.is_symlink())


def capacity(cfg):
    directory = Path(cfg["directory"])
    sizes = [p.stat().st_size for d in days(directory)
             if (p := d / names(d)[0]).is_file() and not p.is_symlink()]
    archive = max(sizes, default=0)
    staging = Path(cfg["staging"])
    target = shutil.disk_usage(directory).free
    scratch = shutil.disk_usage(staging).free
    # Прогноз по предыдущим архивам. На первом запуске действует только нижняя граница.
    available = min(target - archive, scratch - 2 * archive)
    return available, cfg["reserve_gib"] * (1 << 30)


def verify_native(path, skip_artifacts):
    expected = {"backup_information.yml", "db/database.sql.gz", "repositories"}
    if not skip_artifacts:
        expected.add("artifacts.tar.gz")
    with tarfile.open(path, "r:") as archive:
        for member in archive:
            name = member.name.removeprefix("./").rstrip("/")
            if name == "repositories" or name.startswith("repositories/"):
                expected.discard("repositories")
            elif member.isfile() and member.size:
                expected.discard(name)
    require(not expected, "Недостающие компоненты GitLab: " + ", ".join(sorted(expected)))


def capture(cfg):
    directory, staging = map(Path, (cfg["directory"], cfg["staging"]))
    tag = datetime.date.today().strftime("%Y%m%d") + "_" + cfg["source"]
    require(DAY.fullmatch(tag), "Неверный идентификатор")
    final = directory / tag
    if final.exists():
        validate(final)
        return
    work = directory / (tag + ".partial")
    archive = staging / (tag + ARCHIVE)
    require(not archive.exists() and not work.exists(), "Сохранена незавершённая копия, проверьте журнал")
    available, reserve = capacity(cfg)
    require(available >= reserve > 0, "Мало места для создания локальной копии")
    require(re.fullmatch(r"age1[a-z0-9]{58}", cfg["age_recipient"]), "Укажите открытый ключ age")
    paths = cfg["exclude"]
    require(all(re.fullmatch("[a-zA-Z0-9_./-]+", x) for x in paths), "Некорректное исключение")
    work.mkdir(mode=0o700)
    cmd = ["docker", "exec"]
    if paths:
        cmd += ["-e", "SKIP_REPOSITORIES_PATHS=" + ",".join(paths)]
    cmd += [cfg["container"], "gitlab-backup", "create", "BACKUP=" + tag]
    if cfg["skip_artifacts"]:
        cmd += ["SKIP=artifacts"]
    subprocess.run(cmd, check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    require(archive.is_file() and not archive.is_symlink(), "Проверьте каталог GitLab backups")
    verify_native(archive, cfg["skip_artifacts"])
    archived = work / archive.name
    with archive.open("rb") as src, archived.open("xb") as dst:
        shutil.copyfileobj(src, dst, 1 << 20)
        dst.flush()
        os.fsync(dst.fileno())
    require(digest(archive) == digest(archived), "Ошибка при копировании GitLab")
    with subprocess.Popen(["tar", "-C", cfg["config"], "-cf", "-", "."], stdout=subprocess.PIPE,
                          stderr=subprocess.DEVNULL) as tar:
        try:
            subprocess.run(["age", "-r", cfg["age_recipient"], "-o", str(work / "config.tar.age")],
                           stdin=tar.stdout, check=True, stderr=subprocess.DEVNULL)
        finally:
            tar.stdout.close()
        require(tar.wait() == 0, "Ошибка резервирования конфигурации")
    with (work / "config.tar.age").open("rb") as f:
        os.fsync(f.fileno())
    atomic(work / EXCLUDED, json.dumps(dict(repositories=paths, artifacts=cfg["skip_artifacts"])).encode())
    sums = "".join(f"{digest(work / f)}  {f}\n" for f in (archive.name, EXCLUDED, "config.tar.age"))
    atomic(work / "SHA256SUMS", sums.encode())
    work.rename(final)
    fd = os.open(directory, os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)
    validate(final)
    archive.unlink()


def prune(directory, state, keep, folder, source):
    require(keep >= 3, "Минимум три проверенных набора")
    verified = []
    for root in days(directory):
        receipt = state / (root.name + ".verified")
        if not receipt.is_file() or receipt.is_symlink():
            continue
        item = json.loads(receipt.read_text())
        if item["folder"] == folder and item["source"] == source:
            verified.append((root, item))
    if len(verified) <= keep:
        return
    for root, item in verified:
        require(validate(root) == item["checks"], "Копия изменилась, очистка отменена")
    for root, item in verified[:-keep]:
        if {f.name for f in root.iterdir()} == {*item["checks"], "SHA256SUMS"}:
            for name in ("SHA256SUMS", *item["checks"]):
                (root / name).unlink()
            root.rmdir()
