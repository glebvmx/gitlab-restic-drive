from http.server import BaseHTTPRequestHandler, HTTPServer
from time import time
from math import sin


class Metrics(BaseHTTPRequestHandler):
    def do_GET(self):
        sample = dict(probe_success=1, headroom_bytes=int((14 + 2*sin(time()/36))*2**30), reserve_bytes=8*2**30,
                      sync_success=1, access_success=1, capture_success=1,
                      last_verified_timestamp_seconds=int(time())-3600,
                      verified_bytes=4*2**30, pending=0)
        self.send_response(200)
        self.send_header("Content-Type", "text/plain; version=0.0.4")
        self.end_headers()
        self.wfile.write("".join(f"grd_{k} {v}\n" for k, v in sample.items()).encode())


HTTPServer(("0.0.0.0", 8000), Metrics).serve_forever()
