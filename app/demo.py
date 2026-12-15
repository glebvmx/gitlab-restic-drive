"""Стенд создаётся с нуля в одном процессе, без доступа в интернет."""
import io
import json
import os
import random
import secrets
import sys
import tarfile
import tempfile
from pathlib import Path

from emulator import serve
from repository import Repo, digest, names, require, validate


def fixture(work, day):
    root = work / f"203001{day:02}_demo"
    root.mkdir()
    archive = root / names(root)[0]
    with tarfile.open(archive, "w") as tar:
        for name, data in [("backup_information.yml", b"synthetic: true"),
                           ("repositories/demo.bundle", random.Random(42).randbytes(18 << 20)),
                           ("db/database.sql", f"SELECT {day};".encode())]:
            info = tarfile.TarInfo(name)
            info.size = len(data)
            tar.addfile(info, io.BytesIO(data))
    (root / "config.tar.age").write_bytes(b"local fixture only")
    (root / "upstream-excluded").write_text("example/mirror\n")
    (root / "SHA256SUMS").write_text("".join(f"{digest(root / f)}  {f}\n"
                                             for f in (*names(root), "config.tar.age")))
    return root


def main(mode):
    os.umask(0o077)
    with serve() as drive, tempfile.TemporaryDirectory() as tmp:
        work = Path(tmp)
        state = work / "state"
        repo = Repo(state, secrets.token_urlsafe(32), "demo_parent", "demo_repo", demo_port=drive.port)
        print("1. Запуск Restic и локального Drive API")
        repo.run("init")
        one = fixture(work, 1)
        print("2. Первая копия. Drive примет 256 КиБ, затем вернёт HTTP 503")
        first = repo.backup(one, "demo")
        require(drive.faults == 1 and drive.probes and drive.resumed == 1, "Не проверено возобновление")
        print("3. Статус сессии запрошен, отправка продолжилась с байта 262144")
        used = sum(map(len, drive.data.values()))
        (state / (one.name + ".verified")).unlink()
        require(first["snapshot"] == repo.backup(one, "demo")["snapshot"], "Повторная запись")
        require(len(repo.snapshots("gitlab-" + one.name)) == 1, "Дубликат снимка")
        two = fixture(work, 2)
        second = repo.backup(two, "demo")
        delta = sum(map(len, drive.data.values())) - used
        require(0 < delta < first["size"], "Не наблюдается дедупликация")
        print(f"4. Два снимка. Первый занял {used} байт, второй добавил {delta} байт")
        require(len({(tuple(x['parents']), x['name']) for x in drive.files.values()}) == len(drive.files),
                "Дубликат объекта Drive")
        repo.run("check", "--read-data")
        target = work / "restored.tar"
        repo.restore(second, target)
        require(target.read_bytes() == (two / names(two)[0]).read_bytes(), "Восстановленные данные отличаются")
        print("5. Восстановление и побайтовая сверка успешны. SHA-256", digest(target))
        if mode == "chaos":
            (two / names(two)[0]).write_bytes(b"damaged")
            try:
                validate(two)
            except RuntimeError:
                print("6. Подмена локального архива обнаружена")
            else:
                raise RuntimeError("Принят повреждённый архив")
            bad = json.loads(json.dumps(first))
            bad["checks"][names(one)[0]] = "0" * 64
            try:
                repo.restore(bad, work / "bad.tar")
            except RuntimeError:
                require(not (work / "bad.tar").exists(), "Оставлен повреждённый файл")
                print("7. Восстановление с неверной контрольной суммой отклонено")
            else:
                raise RuntimeError("Подмена осталась незамеченной")
        print(f"OK | снимков 2 | ошибок 503 {drive.faults} | возобновлений {drive.resumed} | дубликатов 0")


if __name__ == "__main__":
    main(sys.argv[1] if len(sys.argv) > 1 else "demo")
