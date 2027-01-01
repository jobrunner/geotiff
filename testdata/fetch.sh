#!/bin/sh
# Download the third-party TIFF/GeoTIFF test corpora into testdata/external
# (CI-004). They are not committed; TestExternalCorpus compares every file
# against GDAL (gdalinfo -checksum) at test time.
#
#   sh testdata/fetch.sh [--dir DIR] [--sums FILE]
#   sh testdata/fetch.sh [--dir DIR] --print-sums > testdata/external.sha256
#
# Sources:
#   - GDAL autotest data (MIT/X), at the commit GDAL_AUTOTEST_COMMIT below:
#     the files *.tif and *.tiff, in any case, of autotest/gcore/data,
#     autotest/gcore/data/gtiff and autotest/gdrivers/data/gtiff
#   - libtiff test images:   https://download.osgeo.org/libtiff/pics-3.8.0.tar.gz
#   - OSGeo GeoTIFF samples: https://download.osgeo.org/geotiff/samples/
#
# testdata/external.sha256 lists every file of the corpus with its SHA-256,
# as a path relative to DIR (default testdata/external). The script
# downloads the listed files that are missing and then checks all of them:
# it fails when a file differs from its checksum, when a listed entry is
# not a regular file, and when DIR holds a TIFF file that the list does not
# name, since TestExternalCorpus would test it without a pin. A download
# that fails is an error, never a smaller corpus; HTTP 429, a 5xx status
# and a network error are retried three times with exponential backoff.
#
# --print-sums downloads the corpus afresh into DIR, which must be absent
# or empty, and prints the checksum list. It lists the GDAL files through
# the GitHub API at GDAL_AUTOTEST_COMMIT and verifies each download
# against its git blob id, so the list is tied to that commit. Use it only
# to update the pin, in a pull request of its own.
#
# The downloads use Python's urllib, since the image of the reference
# environment has neither curl nor git. If GEOTIFF_DL_CACHE names a
# directory that holds pics-3.8.0.tar.gz (scripts/reference-env-setup.sh
# puts it there), the archive is taken from there; its checksum is
# verified in either case.
#
# Exit status: 0 when every listed file is present and matches, 1 when a
# file differs or is not listed, 2 on a usage, input or download error.
set -eu

# GDAL master on 2027-01-01 (committed 2027-01-01T00:56:13Z).
GDAL_AUTOTEST_COMMIT=b6f0fbf0d20a0efdf0d63b47169cb8f4d0f0edc3

usage() {
	echo "usage: fetch.sh [--dir DIR] [--sums FILE] [--print-sums]" >&2
	exit 2
}

here=$(cd "$(dirname "$0")" && pwd)
dir=$here/external
sums=$here/external.sha256
print=false
while [ $# -gt 0 ]; do
	case "$1" in
	--dir) [ $# -ge 2 ] || usage; dir=$2; shift 2 ;;
	--sums) [ $# -ge 2 ] || usage; sums=$2; shift 2 ;;
	--print-sums) print=true; shift ;;
	*) usage ;;
	esac
done

exec python3 -I - "$GDAL_AUTOTEST_COMMIT" "$dir" "$sums" "$print" "${GEOTIFF_DL_CACHE:-}" <<'EOF'
import concurrent.futures
import hashlib
import io
import json
import os
import re
import sys
import tarfile
import time
import urllib.error
import urllib.request

commit, root, sums_path, print_sums, dl_cache = sys.argv[1:]
print_sums = print_sums == "true"

GDAL_DIRS = ["autotest/gcore/data", "autotest/gcore/data/gtiff", "autotest/gdrivers/data/gtiff"]
GDAL_RAW = "https://raw.githubusercontent.com/OSGeo/gdal/" + commit + "/"
GDAL_TREE = "https://api.github.com/repos/OSGeo/gdal/git/trees/" + commit + ":"
PICS = ("pics-3.8.0.tar.gz", "https://download.osgeo.org/libtiff/pics-3.8.0.tar.gz",
        "e0e34732b61e1ce49eff2c7a079994c856d2a5f772f5228c84678272bc6829a9")
OSGEO_URL = "https://download.osgeo.org/geotiff/samples/"
# The samples pci/acea.tif, pci/cea.tif, pci/ortho.tif and made_up/tjpeg.tif
# are no longer on the server (HTTP 404 on 2027-01-01).
OSGEO = ["usgs/c41078a1.tif", "usgs/m30dem.tif", "usgs/o41078a1.tif", "usgs/o41078a5.tif",
         "spot/chicago/SP27GTIF.TIF", "spot/chicago/UTM2GTIF.TIF",
         "GeogToWGS84GeoKey/GeogToWGS84GeoKey5.tif", "intergraph/utm.tif",
         "made_up/bogota.tif", "made_up/ilatlon_float.tif", "made_up/ntf_nord.tif"]
OSGEO_NAMES = {"osgeo/" + f.replace("/", "_"): OSGEO_URL + f for f in OSGEO}
LINE = re.compile(r"^([0-9a-f]{64})  ((?:gdal|libtiffpic|osgeo)/[A-Za-z0-9._/+-]+)$")


def fail(status, msg):
    print("fetch.sh: " + msg, file=sys.stderr)
    sys.exit(status)


def is_tiff(name):
    return name.lower().endswith((".tif", ".tiff"))


RETRIES = 3  # after the first attempt, with a backoff of 2, 4 and 8 seconds


def fetch(url):
    """Download url. HTTP 429, a 5xx status and a network error are retried
    RETRIES times with exponential backoff; any other error is final. A
    checksum mismatch is detected by the caller and never retried."""
    req = urllib.request.Request(url, headers={"User-Agent": "geotiff-fetch"})
    for attempt in range(RETRIES + 1):
        try:
            with urllib.request.urlopen(req, timeout=120) as r:
                return r.read()
        except urllib.error.HTTPError as e:
            err, transient = e, e.code == 429 or e.code >= 500
        except OSError as e:
            err, transient = e, True
        if not transient or attempt == RETRIES:
            fail(2, f"download of {url} failed: {err}")
        time.sleep(2 ** (attempt + 1))


def store(rel, data):
    path = os.path.join(root, rel)
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path + ".part", "wb") as f:
        f.write(data)
    os.replace(path + ".part", path)


def pics_members(want):
    """Extract the TIFF files of the libtiff archive, limited to the paths in want unless it is None."""
    name, url, sha = PICS
    cached = os.path.join(dl_cache, name) if dl_cache else ""
    if cached and os.path.isfile(cached):
        with open(cached, "rb") as f:
            data = f.read()
    else:
        data = fetch(url)
    if hashlib.sha256(data).hexdigest() != sha:
        fail(2, f"{name} does not match its checksum {sha}")
    got = set()
    with tarfile.open(fileobj=io.BytesIO(data), mode="r:gz") as tar:
        for m in tar.getmembers():
            if not m.isfile() or not is_tiff(m.name) or not m.name.startswith("libtiffpic/") or ".." in m.name.split("/"):
                continue
            if want is not None and m.name not in want:
                continue
            store(m.name, tar.extractfile(m).read())
            got.add(m.name)
    return got


def gdal_listing():
    """The GDAL autotest TIFF files at the commit, as {path: git blob id}."""
    out = {}
    for d in GDAL_DIRS:
        tree = json.loads(fetch(GDAL_TREE + d))
        if tree.get("truncated"):
            fail(2, f"the GitHub API truncated the listing of {d}")
        for e in tree["tree"]:
            if e["type"] == "blob" and e["mode"] == "100644" and re.fullmatch(r"[^/]*\.tiff?", e["path"], re.IGNORECASE):
                out[d + "/" + e["path"]] = e["sha"]
    return out


def download_all(jobs):
    """Download the jobs (rel, url, check) in parallel; check(data) returns an error or None."""
    def one(job):
        rel, url, check = job
        data = fetch(url)
        err = check(data) if check else None
        if err:
            fail(2, f"{rel}: {err}")
        store(rel, data)
    with concurrent.futures.ThreadPoolExecutor(8) as ex:
        list(ex.map(one, jobs))


def sha256_file(path):
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def corpus_files():
    """The TIFF files below root, as sorted paths relative to it."""
    out = []
    for d, dirs, files in os.walk(root):
        dirs.sort()
        for f in files:
            if is_tiff(f):
                out.append(os.path.relpath(os.path.join(d, f), root).replace(os.sep, "/"))
    return sorted(out)


if print_sums:
    if os.path.isdir(root) and os.listdir(root):
        fail(2, f"{root} is not empty; --print-sums downloads into an absent or empty directory")
    os.makedirs(root, exist_ok=True)

    def blob(sha):
        def check(data):
            got = hashlib.sha1(b"blob %d\0" % len(data) + data).hexdigest()
            return None if got == sha else f"git blob id {got}, want {sha}"
        return check
    jobs = [("gdal/" + p, GDAL_RAW + p, blob(s)) for p, s in sorted(gdal_listing().items())]
    jobs += [(rel, url, None) for rel, url in sorted(OSGEO_NAMES.items())]
    download_all(jobs)
    pics_members(None)
    for rel in corpus_files():
        print(f"{sha256_file(os.path.join(root, rel))}  {rel}")
    sys.exit(0)

if os.path.isdir(os.path.join(root, "gdal", ".git")):
    fail(2, f"{root}/gdal is a clone of an earlier fetch.sh; remove {root} and run the script again")
try:
    with open(sums_path) as f:
        lines = f.read().splitlines()
except OSError as e:
    fail(2, f"cannot read the checksum list: {e}")
want = {}
for n, line in enumerate(lines, 1):
    m = LINE.match(line)
    if not m or m.group(2) in want or ".." in m.group(2).split("/") or not is_tiff(m.group(2)):
        fail(2, f"{sums_path}: line {n}: want \"<sha256>  <gdal|libtiffpic|osgeo>/<path of a TIFF file>\", once per path")
    want[m.group(2)] = m.group(1)
if not want:
    fail(2, f"{sums_path} lists no files")

jobs, pics = [], set()
for rel in sorted(want):
    if os.path.lexists(os.path.join(root, rel)):
        continue
    if rel.startswith("gdal/"):
        jobs.append((rel, GDAL_RAW + rel[len("gdal/"):], None))
    elif rel.startswith("libtiffpic/"):
        pics.add(rel)
    elif rel in OSGEO_NAMES:
        jobs.append((rel, OSGEO_NAMES[rel], None))
    else:
        fail(2, f"{rel} is missing and fetch.sh knows no source for it")
if jobs:
    download_all(jobs)
if pics:
    lost = pics - pics_members(pics)
    if lost:
        fail(2, "not in " + PICS[0] + ": " + ", ".join(sorted(lost)))

bad = [f"{rel}: not listed in {sums_path}" for rel in corpus_files() if rel not in want]
for rel, sha in sorted(want.items()):
    path = os.path.join(root, rel)
    if os.path.islink(path) or not os.path.isfile(path):
        bad.append(f"{rel}: not a regular file")
        continue
    got = sha256_file(path)
    if got != sha:
        bad.append(f"{rel}: checksum {got}, want {sha}")
for b in bad:
    print("fetch.sh: " + b, file=sys.stderr)
if bad:
    sys.exit(1)
print(f"fetch.sh: {len(want)} files match {sums_path} in {root}", file=sys.stderr)
EOF
