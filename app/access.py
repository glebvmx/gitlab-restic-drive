"""Клиент Vault KV v2 и Google OAuth Desktop. Секреты живут в памяти процесса."""
import base64
import datetime as dt
import hashlib
import http.client
import http.server
import json
import re
import secrets
import ssl
import sys
import time
from urllib.parse import parse_qs, urlencode, urlsplit

from repository import Repo, require

SCOPE = "https://www.googleapis.com/auth/drive"
REDIRECT = "http://127.0.0.1:53682/"
FOLDER = "application/vnd.google-apps.folder"


def request(host, path, *, context=None, payload=None, headers=None, form=False):
    conn = http.client.HTTPSConnection(host, timeout=25, context=context)
    try:
        headers = dict(headers or {})
        body = None
        if payload is not None:
            headers["Content-Type"] = "application/x-www-form-urlencoded" if form else "application/json"
            body = urlencode(payload) if form else json.dumps(payload)
        conn.request("GET" if body is None else "POST", path, body, headers)
        response = conn.getresponse()
        require(response.status == 200, f"Внешний API вернул HTTP {response.status}")
        return json.loads(response.read(1 << 20))
    finally:
        conn.close()


class Vault:
    def __init__(self, settings, writer=False):
        cfg = settings["vault"]
        self.host = cfg["host"]
        require(re.fullmatch(r"[a-zA-Z0-9.-]+(:[0-9]+)?", self.host), "Неверный адрес Vault")
        self.context = ssl.create_default_context(cafile=cfg["ca"])
        identity = cfg["writer" if writer else "reader"]
        self.context.load_cert_chain(identity["cert"], identity["key"])
        self.role = identity["role"]
        self.path = "/v1/" + cfg["path"]
        require(re.fullmatch(r"/v1/[\w-]+/data/[\w/-]+", self.path), "Неверный путь KV v2")

    def call(self, payload=None):
        auth = request(self.host, "/v1/auth/cert/login", context=self.context,
                       payload={"name": self.role})["auth"]
        require(set(auth["policies"]) == {self.role} and 0 < auth["lease_duration"] <= 300,
                "Проверьте права и TTL роли Vault")
        return request(self.host, self.path, context=self.context, payload=payload,
                       headers={"X-Vault-Token": auth["client_token"]})["data"]

    def read(self):
        result = self.call()
        return result["metadata"]["version"], result["data"]

    def write(self, version, updated):
        saved = self.call({"options": {"cas": version}, "data": updated})["version"]
        require(self.read() == (saved, updated), "Ошибка проверки записи Vault")
        return saved


def google(client, **grant):
    return request("oauth2.googleapis.com", "/token", payload=dict(client, **grant), form=True)


def connect(cfg, state, data):
    client = data["client"]
    result = google(client, refresh_token=data["refresh_token"], grant_type="refresh_token")
    headers = {"Authorization": "Bearer " + result["access_token"]}

    def get(path):
        return request("www.googleapis.com", "/drive/v3/" + path, headers=headers)

    drive = cfg["drive"]
    account = get("about?fields=user(emailAddress)")["user"]["emailAddress"]
    require(account.casefold() == drive["account"].casefold(), "Неверный аккаунт Drive")
    require(len({drive[k] for k in ("backups", "parent", "repository")}) == 3, "Неверная цепочка папок")
    for key, name, parent in [("backups", "Backups", None), ("parent", "GitLab", drive["backups"]),
                              ("repository", "restic", drive["parent"])]:
        fid = drive[key]
        require(re.fullmatch("[a-zA-Z0-9_-]+", fid), "Неверный ID папки")
        f = get(f"files/{fid}?fields=id,name,parents,shared,trashed,mimeType,capabilities(canAddChildren)")
        require(f["id"] == fid and f["name"] == name and f["mimeType"] == FOLDER
                and not f["shared"] and not f["trashed"] and f["capabilities"]["canAddChildren"]
                and (parent is None or f["parents"] == [parent]), "Проверьте папки и доступ Drive")
    expiry = dt.datetime.now(dt.timezone.utc) + dt.timedelta(seconds=result["expires_in"])
    oauth = dict(client, refresh_token=data["refresh_token"], access_token=result["access_token"],
                 expiry=expiry.isoformat())
    return Repo(state, data["repository_password"], drive["parent"], drive["repository"], oauth=oauth)


def consent(client):
    require(sys.stdin.isatty() and sys.stdout.isatty(), "OAuth требует интерактивный терминал")
    verifier = secrets.token_urlsafe(48)
    challenge = base64.urlsafe_b64encode(hashlib.sha256(verifier.encode()).digest()).decode().rstrip("=")
    state = secrets.token_urlsafe(32)
    reply = {}

    class Callback(http.server.BaseHTTPRequestHandler):
        def log_message(self, *args):
            pass

        def setup(self):
            super().setup()
            self.connection.settimeout(5)

        def do_GET(self):
            path = urlsplit(self.path)
            params = parse_qs(path.query)
            if path.path != "/" or params.get("state") != [state]:
                self.send_error(400)
                return
            reply.update(params)
            self.send_response(200)
            self.send_header("Cache-Control", "no-store")
            self.send_header("Content-Type", "text/plain; charset=utf-8")
            self.end_headers()
            self.wfile.write("Вернитесь в терминал.".encode())

    query = urlencode(dict(client_id=client["client_id"], redirect_uri=REDIRECT, scope=SCOPE,
                           response_type="code", access_type="offline", prompt="consent",
                           state=state, code_challenge=challenge, code_challenge_method="S256"))
    with http.server.HTTPServer(("127.0.0.1", 53682), Callback) as server:
        server.timeout = 2
        print("https://accounts.google.com/o/oauth2/v2/auth?" + query, flush=True)
        deadline = time.monotonic() + 360
        while not reply and time.monotonic() < deadline:
            server.handle_request()
    require("error" not in reply and len(reply.get("code", [])) == 1, "Нет подтверждения OAuth")
    token = google(client, grant_type="authorization_code", code=reply["code"][0],
                   code_verifier=verifier, redirect_uri=REDIRECT)
    require(token.get("refresh_token") and SCOPE in token.get("scope", "").split()
            and not token.get("refresh_token_expires_in"), "Нужен новый долгосрочный доступ Drive")
    return token["refresh_token"]


def authorize(cfg, state, vault):
    version, old = vault.read()
    require(old.get("repository_password"), "Сначала задайте ключ Restic в Vault")
    refresh = consent(old["client"])
    updated = dict(old, refresh_token=refresh)
    candidate = connect(cfg, state, updated)
    if old.get("refresh_token"):
        candidate.run("cat", "config")
    return vault.write(version, updated)
