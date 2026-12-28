#!/usr/bin/env python3
"""Times a server with 100,000 videos and 500,000 photos and watches its memory (Z-05).

usage: scripts/large-test.py [--keep DIR]   # Linux, needs Go and the web app built
"""
import json, os, subprocess, sys, tempfile, time, urllib.request

root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
work = sys.argv[2] if sys.argv[1:2] == ["--keep"] else tempfile.mkdtemp()
data, binary = os.path.join(work, "data"), os.path.join(work, "videoplus")
base = "http://127.0.0.1:18991"
MAX_IDLE_MB, MAX_MS = 100, 1500
MAX_SLOW_MS = 10000  # the duplicate finder compares every photo with others

subprocess.run(["go", "build", "-trimpath", "-ldflags", "-s -w", "-o", binary, "./cmd/videoplus"], cwd=root, check=True, env={**os.environ, "CGO_ENABLED": "0"})
if not os.path.exists(os.path.join(data, "videoplus.db")):
    subprocess.run(["go", "test", "./internal/server", "-run", "TestSeedLarge", "-count=1", "-timeout=30m"], cwd=root, check=True, env={**os.environ, "VIDEOPLUS_SEED": data})

def call(path, body=None, token=None):
    req = urllib.request.Request(base + path, json.dumps(body).encode() if body else None, {"Authorization": "Bearer " + token, "X-Emby-Token": token} if token else {})
    with urllib.request.urlopen(req, timeout=300) as r:
        return r.read()

def memory(pid, field="VmRSS"):
    for line in open(f"/proc/{pid}/status"):
        if line.startswith(field):
            return int(line.split()[1]) // 1000

def report(path, ms, size):
    print(f"{ms:7} ms {memory(server.pid):5} MB  {path}  ({size})", flush=True)
    if ms > (MAX_SLOW_MS if "similar" in path else MAX_MS) or isinstance(size, OSError):
        slow.append(path)

log = open(os.path.join(work, "log"), "w")
start = time.time()
server = subprocess.Popen([binary, "--data", data, "--addr", base[7:]], stdout=log, stderr=log)
slow = []
try:
    while True:
        try:
            call("/api/status"); break
        except OSError:
            if server.poll() is not None:
                sys.exit(open(log.name).read())
            time.sleep(0.02)
    print(f"start {int((time.time() - start) * 1000)} ms")
    time.sleep(45)  # background work that runs at start has finished
    idle = memory(server.pid)
    print(f"idle memory {idle} MB, peak during start {memory(server.pid, 'VmHWM')} MB")
    token = json.loads(call("/api/auth/login", {"name": "Admin", "password": "password1"}))["token"]
    for path in """/api/libraries /api/home /api/items /api/items?library=1&offset=19000 /api/items?library=2&sort=added /api/items?sort=year
        /api/items?search=film+19999 /api/items/20001 /api/items/21001
        /api/photos/timeline /api/photos/items /api/photos/items?offset=400000 /api/photos/items?month=2016-03&limit=20000
        /api/photos/items?favorite=1 /api/photos/items?person=7 /api/photos/items?tag=dog /api/photos/items?type=live
        /api/photos/search?text=beach+2017 /api/photos/search?text=nothinglikethis /api/photos/items/450001
        /api/photos/memories?date=2026-03-05 /api/photos/places /api/photos/tags /api/photos/people /api/photos/spaces
        /api/photos/albums /api/photos/items?album=1 /api/photos/items?album=2
        /api/photos/map?zoom=2 /api/photos/map?zoom=12&south=10&north=11&west=10&east=11 /api/photos/map/towns?text=par /api/photos/similar""".split():
        start = time.time()
        try:
            size = len(call(path, token=token))
        except OSError as e:
            size = e
        ms = int((time.time() - start) * 1000)
        report(path, ms, size)
    # What Jellyfin's phone and TV apps ask for.
    views = {v["CollectionType"]: v["Id"] for v in json.loads(call("/UserViews", token=token))["Items"]}
    show = json.loads(call(f"/Items?parentId={views['tvshows']}&limit=1", token=token))["Items"][0]["Id"]
    for path in [f"/Items?parentId={views['movies']}&limit=100&recursive=true&includeItemTypes=Movie", f"/Items?parentId={views['tvshows']}&limit=100",
                 "/Items?recursive=true&searchTerm=film+19999&limit=50", "/Items/Latest?limit=20", "/UserItems/Resume?limit=12", "/Shows/NextUp?limit=20",
                 f"/Shows/{show}/Episodes", f"/Items?parentId={views['movies']}"]:
        start = time.time()
        try:
            size = len(call(path, token=token))
        except OSError as e:
            size = e
        report(path, int((time.time() - start) * 1000), size)
    peak = memory(server.pid, "VmHWM")
    time.sleep(10)
    print(f"peak memory {peak} MB, {memory(server.pid)} MB ten seconds after the last request")
finally:
    server.terminate(); server.wait()
if idle > MAX_IDLE_MB or slow:
    sys.exit(f"over the limits: idle {idle} MB (limit {MAX_IDLE_MB}), {len(slow)} requests over {MAX_MS} ms")
