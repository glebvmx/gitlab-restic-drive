#!/bin/sh
# Вызывать из корня проверенной рабочей копии.
set -eu
if [ "$#" -ne 1 ]; then
  printf '%s\n' 'Использование: sudo ./deploy/install.sh КАТАЛОГ_РЕЛИЗА' >&2
  exit 2
fi
test "$(id -u)" = 0
for tool in restic python3 docker age tar sha256sum; do command -v "$tool" >/dev/null; done
test "$(uname -sm)" = 'Linux x86_64'
./deploy/verify-artifact "$1"
python3 -c 'import tomllib'
dest=/opt/gitlab-restic-drive
conf=/etc/gitlab-restic-drive
install -d -m755 "$dest" /usr/local/bin /var/lib/node_exporter/textfile_collector
install -d -m700 "$conf" /var/lib/gitlab-restic-drive
install -m644 app/cli.py app/repository.py app/capture.py app/access.py "$dest/"
install -m755 -- "$1/restic-drive-linux-amd64" /usr/local/bin/restic-drive
install -m755 deploy/grd /usr/local/bin/grd
if [ ! -e "$conf/config.toml" ]; then
  install -m600 deploy/config.example.toml "$conf/config.toml"
fi
install -m644 deploy/systemd/grd-* /etc/systemd/system/
systemctl daemon-reload
printf '%s\n' 'Установлено. Заполните config.toml и проверьте Vault до включения таймеров.'
