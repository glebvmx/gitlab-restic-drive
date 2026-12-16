"""Минимальное подмножество Drive v3 для автономной проверки Restic."""
import hashlib
import json
import re
import threading
import uuid
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlsplit

FOLDER = "application/vnd.google-apps.folder"


class Drive:
    def __init__(self):
        self.files = {"demo_repo": dict(id="demo_repo", name="restic", mimeType=FOLDER,
                                       parents=["demo_parent"])}
        self.data = {}
        self.sessions = {}
        self.lock = threading.Lock()
        self.faults = self.probes = self.resumed = self.ranges = 0
        self.pause_commit = False
        self.commit_paused = threading.Event()
        self.resume_response = threading.Event()

    def dispatch(self, method, url, headers, data):
        path = urlsplit(url)
        query = parse_qs(path.query)
        route = path.path.removeprefix("/drive/v3/files")
        if headers.get("Authorization"):
            return 403, {}, {}
        if path.path == "/upload/drive/v3/files":
            if method == "POST":
                sid = uuid.uuid4().hex
                self.sessions[sid] = (json.loads(data), bytearray())
                target = f"http://127.0.0.1:{self.port}{path.path}?upload_id={sid}"
                return 200, {"Location": target}, {}
            sid = query["upload_id"][0]
            meta, buf = self.sessions[sid]
            span = headers["Content-Range"]
            if span.startswith("bytes */"):
                self.probes += 1
            else:
                start, end, size = map(int, re.fullmatch(r"bytes (\d+)-(\d+)/(\d+)", span).groups())
                if start != len(buf) or end-start+1 != len(data):
                    return 400, {}, {}
                if not self.faults and len(data) >= 524288:
                    self.faults += 1
                    buf.extend(data[:262144])
                    return 503, {}, {}
                if start == 262144:
                    self.resumed += 1
                buf.extend(data)
                if len(buf) == size:
                    if meta["id"] in self.files:
                        return 409, {}, {}
                    meta.update(size=str(size), sha256Checksum=hashlib.sha256(buf).hexdigest())
                    self.files[meta["id"]] = meta
                    self.data[meta["id"]] = bytes(buf)
                    del self.sessions[sid]
                    return 200, {}, meta
            return 308, {"Range": f"bytes=0-{len(buf)-1}"}, {}
        if route == "/generateIds":
            return 200, {}, {"ids": [uuid.uuid4().hex]}
        if not route:
            if method == "POST":
                meta = json.loads(data)
                if meta["id"] in self.files:
                    return 409, {}, {}
                self.files[meta["id"]] = meta
                return 200, {}, meta
            fields = re.findall("'([^']*)'", query["q"][0])
            items = [f for f in self.files.values() if f["parents"] == fields[:1]
                     and (len(fields) == 1 or fields[1] == f["name"])]
            return 200, {}, {"files": items}
        fid = route.lstrip("/")
        if fid not in self.files:
            return 404, {}, {"error": {"code": 404}}
        if method == "DELETE":
            del self.files[fid]
            self.data.pop(fid, None)
            return 204, {}, b""
        if query.get("alt") != ["media"]:
            return 200, {}, self.files[fid]
        content = self.data[fid]
        if "Range" in headers:
            self.ranges += 1
            start, end = headers["Range"][6:].split("-")
            start = int(start)
            end = min(int(end) if end else len(content)-1, len(content)-1)
            if start > end:
                return 416, {}, b""
            return 206, {"Content-Range": f"bytes {start}-{end}/{len(content)}"}, content[start:end+1]
        return 200, {}, content


@contextmanager
def serve():
    drive = Drive()

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *args):
            pass

        def dispatch(self):
            raw = self.rfile.read(int(self.headers.get("Content-Length", "0")))
            with drive.lock:
                status, headers, body = drive.dispatch(self.command, self.path, self.headers, raw)
                pause = drive.pause_commit and status == 200 and self.command == "PUT"
                if pause:
                    drive.pause_commit = False
                if not isinstance(body, bytes):
                    body = json.dumps(body).encode()
                    headers["Content-Type"] = "application/json"
            if pause:
                drive.commit_paused.set()
                drive.resume_response.wait(60)
            try:
                self.send_response(status)
                for name, value in headers.items():
                    self.send_header(name, value)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
            except (BrokenPipeError, ConnectionResetError):
                if not drive.commit_paused.is_set():
                    raise

        do_GET = do_PUT = do_POST = do_DELETE = dispatch

    with ThreadingHTTPServer(("127.0.0.1", 0), Handler) as http:
        drive.port = http.server_port
        thread = threading.Thread(target=http.serve_forever, daemon=True)
        thread.start()
        try:
            yield drive
        finally:
            http.shutdown()
            thread.join()
