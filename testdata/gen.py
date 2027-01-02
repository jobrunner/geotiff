#!/usr/bin/env python3
"""Generate the GDAL conformance corpus in testdata/gdal.

Every file is written by GDAL and then decoded by GDAL again; the decoded
pixels (band sequential, little-endian, as written by GDAL's ENVI driver) are
the reference the Go tests compare against. Run from the repository root:

    python3 -I testdata/gen.py [--out DIR]
    python3 -I testdata/gen.py --extended --seed N [--count K] --out DIR
    python3 -I testdata/gen.py --sparse-bigtiff OUT [--out DIR]

DIR defaults to testdata/gdal. An existing DIR is replaced only if it is
empty or holds a manifest.json from an earlier run.

With --extended, the script writes the extended corpus instead: K random
variants (default 48) of data type, band count, size, byte order,
compression, predictor, tiling, BigTIFF and overviews, chosen by the seed
N with the integer hash mix(), so that the same seed gives the same files
and references in the same environment. Its manifest records the seed and
the creation options of every case. The scheduled workflow
differential.yml writes it with the run id as the seed, and
TestExtendedCorpus compares the library with it.

A BigTIFF whose last tile lies beyond 4 GiB is too large to commit. The
corpus therefore holds a template per byte order and the recipe in
bigtiff_offset_4gib.json that turns it into the sparse file (see
sparse_bigtiff()); the pixel hash in the recipe is GDAL's decoding of
that sparse file. With --sparse-bigtiff, the script writes the sparse
files of the templates in DIR into the directory OUT, which must not
exist; TestBigTIFFOffsetAbove4GiB builds the same files itself.

Requires GDAL >= 3.11 (gdal_translate, gdalinfo, gdaladdo, gdaltransform)
and PROJ (proj) on PATH. Only the Python standard library is used. The
reference corpus is produced in the pinned reference environment by
scripts/regen.sh.
"""

import argparse
import hashlib
import json
import math
import os
import platform
import shutil
import struct
import subprocess
import sys
import tempfile

ROOT = os.path.dirname(os.path.abspath(__file__))
OUT = os.path.join(ROOT, "gdal")
W, H = 61, 47  # odd sizes give partial tiles and a short last strip

# ENVI data type codes and struct formats.
ENVI = {
    "Byte": (1, "B"), "Int16": (2, "h"), "Int32": (3, "i"), "Float32": (4, "f"),
    "Float64": (5, "d"), "CFloat32": (6, "ff"), "CFloat64": (9, "dd"),
    "UInt16": (12, "H"), "UInt32": (13, "I"), "Int64": (14, "q"), "UInt64": (15, "Q"),
}


def run(*args):
    r = subprocess.run(args, capture_output=True, text=True)
    if r.returncode != 0:
        raise RuntimeError(" ".join(args) + "\n" + r.stderr)
    return r.stdout


# The inputs use integer arithmetic only. math.sin and math.cos are not
# correctly rounded and differ by one unit in the last place between C
# libraries (macOS and glibc), which changed the 64-bit and float inputs and
# thus the references from one environment to the next.
M64 = (1 << 64) - 1
D = 1_000_000  # field() returns a fraction of D


def mix(seed, x, y, b):
    """splitmix64-style hash of the pixel coordinates (as in lerc/testdata/gen.py)."""
    z = (seed * 1000003 + y * 7919 + x * 104729 + b * 15485863) & M64
    z = ((z ^ (z >> 30)) * 0xBF58476D1CE4E5B9) & M64
    z = ((z ^ (z >> 27)) * 0x94D049BB133111EB) & M64
    return z ^ (z >> 31)


def tri(n, period):
    """Triangle wave with the given even period, from 0 to period // 2."""
    n %= period
    return min(n, period - n)


def field(x, y, b, seed):
    """A smooth field plus noise of +-5 %, as an integer from 0 to D."""
    s = tri(x + 7 * b + 11, 44)  # 0..22, like sin(x / 7 + b)
    c = tri(y + 32 - 5 * b, 32)  # 0..16, like cos(y / 5 - b)
    f = (s * D // 22 + c * D // 16) // 2 + mix(seed, x, y, b) % (D // 10 + 1) - D // 20
    return min(max(f, 0), D)


def value(dtype, x, y, b, seed):
    """A smooth field plus noise, spanning most of the type's range."""
    f = field(x, y, b, seed)
    if dtype == "Byte":
        return f * 255 // D
    if dtype == "Int16":
        return f * 60000 // D - 30000
    if dtype == "UInt16":
        return f * 65535 // D
    if dtype == "Int32":
        return f * 4_000_000_000 // D - 2_000_000_000
    if dtype == "UInt32":
        return f * 4_200_000_000 // D
    if dtype == "Int64":
        return f * 2**62 // D - 2**61 + mix(seed, x, y, b + 1000) % 1024
    if dtype == "UInt64":
        return f * 2**63 // D + 2**62 + mix(seed, x, y, b + 1000) % 1024
    t = f / D  # one correctly rounded division
    if dtype in ("Float32", "Float64"):
        return (t - 0.3) * 1234.5678
    if dtype in ("CFloat32", "CFloat64"):
        return ((t - 0.3) * 99.5, (0.7 - t) * 12.25)
    raise ValueError(dtype)


def write_envi(path, dtype, bands, seed=1, w=W, h=H):
    code, fmt = ENVI[dtype]
    with open(path + ".bin", "wb") as f:
        for b in range(bands):
            for y in range(h):
                for x in range(w):
                    v = value(dtype, x, y, b, seed)
                    f.write(struct.pack("<" + fmt, *(v if isinstance(v, tuple) else (v,))))
    with open(path + ".hdr", "w") as f:
        f.write(f"ENVI\nsamples = {w}\nlines = {h}\nbands = {bands}\nheader offset = 0\n"
                f"file type = ENVI Standard\ndata type = {code}\ninterleave = bsq\nbyte order = 0\n")
    return path + ".bin"


GEO = ["-a_srs", "EPSG:32632", "-a_ullr", "500000", "5400000", str(500000 + W * 30), str(5400000 - H * 30)]


def reference(tif, work, keep_raw=False, extra=()):
    """Decode tif with GDAL and return (sha256, raw-or-None)."""
    ref = os.path.join(work, "ref")
    for ext in (".bin", ".hdr", ".bin.aux.xml"):
        if os.path.exists(ref + ext):
            os.remove(ref + ext)
    # -a_gt sidesteps the ENVI driver's refusal of rotated transforms.
    gt = [] if extra else ["-a_gt", "0", "1", "0", "0", "0", "-1"]
    # ENVI cannot store complex integers, signed bytes or half floats: widen them.
    ot = {"CInt16": ["-ot", "CFloat64"], "CInt32": ["-ot", "CFloat64"], "Float16": ["-ot", "Float32"],
          "Int8": ["-ot", "Int16"]}
    run("gdal_translate", "-q", "-of", "ENVI", "-co", "INTERLEAVE=BSQ", *gt,
        *ot.get(info(tif)["type"], []), *extra, tif, ref + ".bin")
    data = open(ref + ".bin", "rb").read()
    return hashlib.sha256(data).hexdigest(), (data if keep_raw else None)


def proj_version():
    """The PROJ release as reported by the proj program, e.g. "9.8.1"."""
    r = subprocess.run(["proj"], stdin=subprocess.DEVNULL, capture_output=True, text=True)
    f = (r.stdout + r.stderr).split()
    if len(f) < 2 or f[0] != "Rel.":
        raise RuntimeError("cannot determine the PROJ version")
    return f[1].rstrip(",")


def info(tif):
    j = json.loads(run("gdalinfo", "-json", "-nomd", tif))
    out = {"width": j["size"][0], "height": j["size"][1], "bands": len(j["bands"]),
           "type": j["bands"][0]["type"]}
    if "geoTransform" in j:
        out["geotransform"] = j["geoTransform"]
    nd = j["bands"][0].get("noDataValue")
    if nd is not None:
        nd = float(nd)
        out["nodata"] = "nan" if math.isnan(nd) else nd  # JSON has no NaN
    epsg = (j.get("stac") or {}).get("proj:epsg")
    if epsg:
        out["epsg"] = epsg
    gt = j.get("geoTransform")
    if gt and j.get("coordinateSystem", {}).get("wkt"):
        # Probe point: centre of pixel (7, 5), transformed to WGS84 by PROJ.
        x = gt[0] + 7.5 * gt[1] + 5.5 * gt[2]
        y = gt[3] + 7.5 * gt[4] + 5.5 * gt[5]
        # With the raster as input, gdaltransform takes pixel/line
        # coordinates and prints lon/lat (traditional GIS order).
        r = subprocess.run(["gdaltransform", "-t_srs", "EPSG:4326", "-output_xy", tif],
                           input="7.5 5.5\n", capture_output=True, text=True)
        if r.returncode == 0 and r.stdout.strip():
            lon, lat = map(float, r.stdout.split()[:2])
            out["probe"] = {"x": x, "y": y, "lon": lon, "lat": lat}
    ov = j["bands"][0].get("overviews")
    if ov:
        out["overviews"] = [o["size"] for o in ov]
    return out


def make_add(out, work, cases):
    """Return add(name, src, *opts, ...), which writes the case name into out
    with gdal_translate and appends its references to cases. record adds
    fields to the manifest case."""

    def add(name, src, *opts, lossy=False, ovr_ref=False, windows=(), translate=("gdal_translate",), post=None,
            note="", record=None):
        tif = os.path.join(out, name + ".tif")
        run(*translate, "-q", *opts, src, tif)
        if post:
            post(tif)
        for aux in (tif + ".aux.xml",):
            if os.path.exists(aux):
                os.remove(aux)
        sha, raw = reference(tif, work, keep_raw=lossy)
        c = {"file": name + ".tif", "sha256": sha}
        c.update(info(tif))
        if lossy:
            with open(os.path.join(out, name + ".ref"), "wb") as f:
                f.write(raw)
            c["ref"] = name + ".ref"
        if ovr_ref:
            c["overview1_sha256"], _ = reference(tif, work, extra=("-ovr", "0"))
        if windows:
            # Window reads: srcwin (x, y, width, height) in full resolution
            # pixels, read from the full resolution image (ovr None) or from
            # overview ovr, which GDAL numbers from 0 for the first overview.
            # With -ovr, gdal_translate reads the window from the overview
            # and reduces the output size by the overview factor.
            c["windows"] = []
            for wname, ovr, win in windows:
                extra = ("-srcwin", *map(str, win)) + (("-ovr", str(ovr)) if ovr is not None else ())
                sha, _ = reference(tif, work, extra=extra)
                c["windows"].append({"name": wname, "ovr": ovr, "srcwin": list(win), "sha256": sha})
        if note:
            c["note"] = note
        if record:
            c.update(record)
        cases.append(c)

    return add


def write_manifest(cases, extra):
    """Write OUT/manifest.json with the tool versions, the fields of extra and the cases."""
    m = {"gdal": run("gdalinfo", "--version").strip(), "proj": proj_version(), "python": platform.python_version()}
    m.update(extra)
    m["cases"] = cases
    with open(os.path.join(OUT, "manifest.json"), "w") as f:
        json.dump(m, f, indent=1)


# The extended corpus: lossless variants only, so that every case has an
# exact pixel hash. LERC is lossless with its default MAX_Z_ERROR of 0 and
# supports neither 64-bit integers nor complex types. Floating-point LERC
# stays little-endian: for a big-endian file, GDAL 3.13.2 hands the
# byte-swapped samples to the LERC encoder, which stores every swapped
# value that reads as NaN as masked, and decodes such a sample as a
# byte-swapped NaN (a denormal). GDAL's decoding is then no reference.
EXT_CODECS = ["NONE", "LZW", "DEFLATE", "PACKBITS", "ZSTD", "LZMA", "LERC", "LERC_DEFLATE", "LERC_ZSTD"]
LERC_TYPES = {"Byte", "Int16", "UInt16", "Int32", "UInt32", "Float32", "Float64"}
EXT_MAX_SIZE = 160


def choose(seed, i, k, options):
    """Option k of case i, chosen by the seed with mix(); no random module."""
    return options[mix(seed, i, k, 99) % len(options)]


def extended(add, work, seed, count):
    """Write count random variants of the conformance cases (gen.py --extended)."""
    for i in range(count):
        dt = choose(seed, i, 0, list(ENVI))
        bands = choose(seed, i, 1, [1, 1, 3])
        w = 1 + mix(seed, i, 2, 99) % EXT_MAX_SIZE
        h = 1 + mix(seed, i, 3, 99) % EXT_MAX_SIZE
        codec = choose(seed, i, 4, [c for c in EXT_CODECS if not c.startswith("LERC") or dt in LERC_TYPES])
        preds = ["1"]
        if codec in ("LZW", "DEFLATE", "ZSTD", "LZMA") and not dt.startswith("C"):
            preds = ["1", "2"] + (["3"] if dt in ("Float32", "Float64") else [])
        pred = choose(seed, i, 5, preds)
        big_ok = not (codec.startswith("LERC") and dt in ("Float32", "Float64"))
        opts = ["-co", f"COMPRESS={codec}", "-co", f"PREDICTOR={pred}",
                "-co", "ENDIANNESS=" + choose(seed, i, 6, ["LITTLE", "BIG"] if big_ok else ["LITTLE"]),
                "-co", "BIGTIFF=" + choose(seed, i, 7, ["NO", "YES"])]
        tiled = choose(seed, i, 8, [True, False])
        if tiled:
            opts += ["-co", "TILED=YES", "-co", f"BLOCKXSIZE={choose(seed, i, 9, [16, 32, 48, 64])}",
                     "-co", f"BLOCKYSIZE={choose(seed, i, 10, [16, 32, 48, 64])}"]
        else:
            opts += ["-co", f"BLOCKYSIZE={1 + mix(seed, i, 11, 99) % h}"]
        if bands > 1:
            opts += ["-co", "INTERLEAVE=" + choose(seed, i, 12, ["PIXEL", "BAND"])]
        levels = choose(seed, i, 13, [[], [2], [2, 4]]) if min(w, h) >= 8 else []
        geo = ["-a_srs", "EPSG:32632", "-a_ullr", "500000", "5400000", str(500000 + w * 30), str(5400000 - h * 30)]
        name = f"ext{i:03d}_{dt.lower()}_{codec.lower()}_p{pred}_{'tiled' if tiled else 'strip'}"
        src = write_envi(os.path.join(work, f"ext{i:03d}"), dt, bands, seed=mix(seed, i, 14, 99), w=w, h=h)

        def post(tif, levels=levels):
            if levels:
                run("gdaladdo", "-q", "-r", "nearest", tif, *map(str, levels))
        add(name, src, *geo, *opts, ovr_ref=bool(levels), post=post,
            record={"options": opts, "overview_levels": levels})


# BigTIFF with its last tile beyond 4 GiB (TestBigTIFFOffsetAbove4GiB).
# The sparse file is the template up to byte split at offset 0 and the
# rest of the template, the data of the last tile, at offset split +
# SPARSE_SHIFT; the bytes between are a hole that reads as zeros.
SPARSE_SHIFT = 1 << 32
SPARSE_RECIPE = "bigtiff_offset_4gib.json"
TAG_TILE_OFFSETS, TAG_TILE_BYTE_COUNTS = 324, 325
SHORT, LONG, LONG8 = 3, 4, 16
INT_FORMATS = {SHORT: "H", LONG: "I", LONG8: "Q"}


def bigtiff_array(data, bo, entry):
    """Return (type, position, values) of the SHORT, LONG or LONG8 array of a BigTIFF entry."""
    typ, count = struct.unpack(bo + "HQ", data[entry + 2:entry + 12])
    fmt = bo + INT_FORMATS[typ] * count
    pos = entry + 12
    if struct.calcsize(fmt) > 8:
        pos, = struct.unpack(bo + "Q", data[pos:pos + 8])
    return typ, pos, list(struct.unpack(fmt, data[pos:pos + struct.calcsize(fmt)]))


def sparse_template(tif):
    """Turn the single image BigTIFF tif into a template: the data of its
    last tile moves to the end, its old place is zeroed and its offset in
    the LONG8 array that GDAL writes for a BigTIFF points SPARSE_SHIFT
    bytes further. Returns (template, split), split being the old end."""
    data = bytearray(open(tif, "rb").read())
    bo = {b"II": "<", b"MM": ">"}[bytes(data[:2])]
    version, bytesize, _, ifd = struct.unpack(bo + "HHHQ", data[2:16])
    if version != 43 or bytesize != 8:
        raise RuntimeError(tif + " is no BigTIFF")
    n, = struct.unpack(bo + "Q", data[ifd:ifd + 8])
    entries = {}
    for k in range(n):
        e = ifd + 8 + 20 * k
        entries[struct.unpack(bo + "H", data[e:e + 2])[0]] = e
    offs_type, offs_pos, offs = bigtiff_array(data, bo, entries[TAG_TILE_OFFSETS])
    if offs_type != LONG8:
        raise RuntimeError(f"{tif}: TileOffsets of type {offs_type}, want LONG8")
    _, _, counts = bigtiff_array(data, bo, entries[TAG_TILE_BYTE_COUNTS])
    if len(offs) < 2:
        raise RuntimeError(tif + " has a single tile")
    start, length = offs[-1], counts[-1]
    tile = bytes(data[start:start + length])
    data[start:start + length] = bytes(length)
    split = len(data)
    offs[-1] = split + SPARSE_SHIFT
    struct.pack_into(bo + "Q" * len(offs), data, offs_pos, *offs)
    return bytes(data) + tile, split


def write_sparse(path, template, split, size):
    """Write the sparse file of template to path."""
    with open(path, "wb") as f:
        f.write(template[:split])
        f.truncate(size)
        f.seek(split + SPARSE_SHIFT)
        f.write(template[split:])


def sparse_bigtiff(out, work):
    """Write the templates and the recipe of the 4 GiB BigTIFF case into out."""
    w, h = 64, 32  # two 32 x 32 tiles; the second moves beyond 4 GiB
    src = write_envi(os.path.join(work, "sparse"), "UInt16", 1, seed=11, w=w, h=h)
    geo = ["-a_srs", "EPSG:32632", "-a_ullr", "500000", "5400000", str(500000 + w * 30), str(5400000 - h * 30)]
    cases = []
    for order, suffix in (("LITTLE", "le"), ("BIG", "be")):
        tif = os.path.join(work, f"sparse_{suffix}.tif")
        run("gdal_translate", "-q", *geo, "-co", "BIGTIFF=YES", "-co", f"ENDIANNESS={order}",
            "-co", "TILED=YES", "-co", "BLOCKXSIZE=32", "-co", "BLOCKYSIZE=32",
            "-co", "COMPRESS=DEFLATE", "-co", "PREDICTOR=2", src, tif)
        want, _ = reference(tif, work)
        template, split = sparse_template(tif)
        size = SPARSE_SHIFT + len(template)
        sparse = os.path.join(work, f"sparse_{suffix}_4gib.tif")
        write_sparse(sparse, template, split, size)
        sha, _ = reference(sparse, work)
        os.remove(sparse)
        if sha != want:
            raise RuntimeError(f"GDAL decodes the sparse {order} BigTIFF differently from its source")
        name = f"bigtiff_offset_4gib_{suffix}.tmpl"
        with open(os.path.join(out, name), "wb") as f:
            f.write(template)
        cases.append({"template": name, "byte_order": order.lower(), "split": split, "size": size,
                      "width": w, "height": h, "type": "UInt16", "sha256": sha})
    with open(os.path.join(out, SPARSE_RECIPE), "w") as f:
        json.dump({"shift": SPARSE_SHIFT, "cases": cases}, f, indent=1)
        f.write("\n")


def write_sparse_files(src, out):
    """Write the sparse file of every template in src into out (gen.py --sparse-bigtiff)."""
    with open(os.path.join(src, SPARSE_RECIPE)) as f:
        recipe = json.load(f)
    if recipe["shift"] != SPARSE_SHIFT:
        sys.exit(f"gen.py: {SPARSE_RECIPE} has shift {recipe['shift']}, want {SPARSE_SHIFT}")
    os.makedirs(out)
    for c in recipe["cases"]:
        with open(os.path.join(src, c["template"]), "rb") as f:
            template = f.read()
        path = os.path.join(out, c["template"].removesuffix(".tmpl") + ".tif")
        write_sparse(path, template, c["split"], c["size"])
        print(f"{path}: {c['size']} bytes, pixel sha256 {c['sha256']}", file=sys.stderr)


def main():
    global OUT
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--out", default=None, help="output directory (default: %s)" % OUT)
    ap.add_argument("--extended", action="store_true", help="write the extended corpus (needs --seed and --out)")
    ap.add_argument("--seed", type=int, help="seed of the extended corpus, 0 <= N < 2**63")
    ap.add_argument("--count", type=int, default=48, help="cases of the extended corpus (default: %(default)s)")
    ap.add_argument("--sparse-bigtiff", metavar="OUT",
                    help="write the sparse 4 GiB BigTIFFs of the templates in --out (default: %s) into OUT" % OUT)
    args = ap.parse_args()
    if args.sparse_bigtiff is not None:
        if args.extended or args.seed is not None:
            ap.error("--sparse-bigtiff excludes --extended and --seed")
        if os.path.exists(args.sparse_bigtiff):
            ap.error(args.sparse_bigtiff + " exists")
        write_sparse_files(os.path.abspath(args.out or OUT), args.sparse_bigtiff)
        return
    if args.extended:
        if args.seed is None or not 0 <= args.seed < 2**63 or args.count < 1 or args.out is None:
            ap.error("--extended needs --seed N with 0 <= N < 2**63, --count K >= 1 and --out DIR")
        if os.path.abspath(args.out) == OUT:
            ap.error("--extended does not write into " + OUT)
    elif args.seed is not None:
        ap.error("--seed needs --extended")
    OUT = os.path.abspath(args.out or OUT)
    # Replace only an earlier output of this script or an empty directory.
    if os.path.exists(OUT):
        if os.listdir(OUT) and not os.path.isfile(os.path.join(OUT, "manifest.json")):
            sys.exit(f"gen.py: {OUT} is not empty and has no manifest.json; not deleting it")
        shutil.rmtree(OUT)
    os.makedirs(OUT)
    work = tempfile.mkdtemp()
    cases = []

    add = make_add(OUT, work, cases)

    if args.extended:
        extended(add, work, args.seed, args.count)
        write_manifest(cases, {"seed": args.seed, "extended": True})
        shutil.rmtree(work)
        print(f"{len(cases)} files of the extended corpus (seed {args.seed}) written to {OUT}", file=sys.stderr)
        return

    bases = {}
    for dt in ENVI:
        bases[(dt, 1)] = write_envi(os.path.join(work, f"base_{dt}_1"), dt, 1)
        bases[(dt, 3)] = write_envi(os.path.join(work, f"base_{dt}_3"), dt, 3)

    int_types = ["Byte", "Int16", "UInt16", "Int32", "UInt32", "Int64", "UInt64"]
    float_types = ["Float32", "Float64"]
    codecs = ["NONE", "LZW", "DEFLATE", "PACKBITS", "ZSTD", "LZMA"]

    # Every lossless codec x data type x predictor, tiled and striped.
    for dt in int_types + float_types:
        preds = ["1", "2"] + (["3"] if dt in float_types else [])
        for c in codecs:
            for p in preds:
                if c in ("NONE", "PACKBITS") and p != "1":
                    continue
                for layout, lo in (("tiled", ["-co", "TILED=YES", "-co", "BLOCKXSIZE=16", "-co", "BLOCKYSIZE=16"]),
                                   ("strip", ["-co", "BLOCKYSIZE=10"])):
                    add(f"{dt.lower()}_{c.lower()}_p{p}_{layout}", bases[(dt, 1)], *GEO,
                        "-co", f"COMPRESS={c}", "-co", f"PREDICTOR={p}", *lo)

    # Int8 (signed byte) and Float16, converted from wider bases.
    for c, p in (("NONE", "1"), ("LZW", "2"), ("DEFLATE", "2")):
        add(f"int8_{c.lower()}_p{p}", bases[("Int16", 1)], *GEO, "-ot", "Int8", "-scale", "-30000", "30000", "-127", "127",
            "-co", f"COMPRESS={c}", "-co", f"PREDICTOR={p}", "-co", "TILED=YES", "-co", "BLOCKXSIZE=16", "-co", "BLOCKYSIZE=16")
    for c, p in (("NONE", "1"), ("LZW", "2"), ("DEFLATE", "3"), ("ZSTD", "3")):
        add(f"float16_{c.lower()}_p{p}", bases[("Float32", 1)], *GEO, "-ot", "Float16",
            "-co", f"COMPRESS={c}", "-co", f"PREDICTOR={p}")
    # Float32 stored as 16-bit half floats via NBITS.
    add("float32_nbits16", bases[("Float32", 1)], *GEO, "-co", "NBITS=16", "-co", "COMPRESS=LZW")

    # Complex types.
    for dt in ("CFloat32", "CFloat64"):
        add(f"{dt.lower()}_deflate", bases[(dt, 1)], *GEO, "-co", "COMPRESS=DEFLATE")
    for dt in ("CInt16", "CInt32"):
        add(f"{dt.lower()}_none", bases[("CFloat64", 1)], *GEO, "-ot", dt)

    # Multi band, pixel vs band interleaved, with predictor.
    for dt in ("Byte", "UInt16", "Float32"):
        for il in ("PIXEL", "BAND"):
            for c, p in (("LZW", "2"), ("DEFLATE", "3" if dt == "Float32" else "2"), ("ZSTD", "1")):
                add(f"rgb_{dt.lower()}_{il.lower()}_{c.lower()}_p{p}", bases[(dt, 3)], *GEO, "-co", f"INTERLEAVE={il}",
                    "-co", f"COMPRESS={c}", "-co", f"PREDICTOR={p}", "-co", "TILED=YES",
                    "-co", "BLOCKXSIZE=32", "-co", "BLOCKYSIZE=16")

    # Odd bit depths (NBITS).
    for nb in (1, 2, 3, 4, 5, 7):
        add(f"byte_nbits{nb}", bases[("Byte", 1)], *GEO, "-scale", "0", "255", "0", str(2**nb - 1),
            "-co", f"NBITS={nb}", "-co", "COMPRESS=LZW")
    for nb in (9, 12, 15):
        add(f"uint16_nbits{nb}", bases[("UInt16", 1)], *GEO, "-scale", "0", "65535", "0", str(2**nb - 1),
            "-co", f"NBITS={nb}", "-co", "TILED=YES", "-co", "BLOCKXSIZE=16", "-co", "BLOCKYSIZE=16")
    for nb in (17, 24, 31):
        add(f"uint32_nbits{nb}", bases[("UInt32", 1)], *GEO, "-scale", "0", "4200000000", "0", str(2**nb - 1),
            "-co", f"NBITS={nb}", "-co", "COMPRESS=DEFLATE")
    add("rgb_nbits12_pixel", bases[("UInt16", 3)], *GEO, "-scale", "0", "65535", "0", "4095", "-co", "NBITS=12")

    # Big-endian files and BigTIFF.
    for dt, c, p in (("Int16", "LZW", "2"), ("Float32", "DEFLATE", "3"), ("Float64", "NONE", "1"),
                     ("UInt32", "ZSTD", "2"), ("Int64", "LZW", "2"), ("CFloat32", "NONE", "1")):
        add(f"{dt.lower()}_bigendian_{c.lower()}_p{p}", bases[(dt, 1)], *GEO, "-co", "ENDIANNESS=BIG",
            "-co", f"COMPRESS={c}", "-co", f"PREDICTOR={p}")
    add("uint16_nbits12_bigendian", bases[("UInt16", 1)], *GEO, "-scale", "0", "65535", "0", "4095",
        "-co", "NBITS=12", "-co", "ENDIANNESS=BIG")
    add("rgb_float32_bigendian_pixel_p3", bases[("Float32", 3)], *GEO, "-co", "ENDIANNESS=BIG",
        "-co", "COMPRESS=LZW", "-co", "PREDICTOR=3", "-co", "INTERLEAVE=PIXEL")
    for c in ("NONE", "LZW", "ZSTD"):
        add(f"bigtiff_int16_{c.lower()}", bases[("Int16", 1)], *GEO, "-co", "BIGTIFF=YES",
            "-co", f"COMPRESS={c}", "-co", "TILED=YES", "-co", "BLOCKXSIZE=16", "-co", "BLOCKYSIZE=16")
    add("bigtiff_bigendian_float64", bases[("Float64", 1)], *GEO, "-co", "BIGTIFF=YES", "-co", "ENDIANNESS=BIG")

    # Lossy codecs (compared with tolerance against GDAL's decoding).
    for q, il in ((75, "PIXEL"), (90, "BAND")):
        add(f"rgb_jpeg_q{q}_{il.lower()}", bases[("Byte", 3)], *GEO, "-co", "COMPRESS=JPEG", "-co", f"JPEG_QUALITY={q}",
            "-co", f"INTERLEAVE={il}", "-co", "TILED=YES", "-co", "BLOCKXSIZE=32", "-co", "BLOCKYSIZE=32", lossy=True)
    add("rgb_jpeg_ycbcr", bases[("Byte", 3)], *GEO, "-co", "COMPRESS=JPEG", "-co", "PHOTOMETRIC=YCBCR",
        "-co", "TILED=YES", "-co", "BLOCKXSIZE=32", "-co", "BLOCKYSIZE=32", lossy=True)
    add("rgb_jpeg_ycbcr_strip", bases[("Byte", 3)], *GEO, "-co", "COMPRESS=JPEG", "-co", "PHOTOMETRIC=YCBCR",
        "-co", "BLOCKYSIZE=16", lossy=True)
    add("gray_jpeg", bases[("Byte", 1)], *GEO, "-co", "COMPRESS=JPEG", lossy=True)
    add("rgb_webp_lossy", bases[("Byte", 3)], *GEO, "-co", "COMPRESS=WEBP", "-co", "WEBP_LEVEL=80",
        "-co", "TILED=YES", "-co", "BLOCKXSIZE=32", "-co", "BLOCKYSIZE=32", lossy=True)
    add("rgb_webp_lossless", bases[("Byte", 3)], *GEO, "-co", "COMPRESS=WEBP", "-co", "WEBP_LOSSLESS=YES",
        "-co", "TILED=YES", "-co", "BLOCKXSIZE=32", "-co", "BLOCKYSIZE=32")
    rgba = os.path.join(work, "rgba.tif")
    run("gdal_translate", "-q", "-b", "1", "-b", "2", "-b", "3", "-b", "1", "-colorinterp_4", "alpha",
        bases[("Byte", 3)], rgba)
    add("rgba_webp_lossless", rgba, *GEO, "-co", "COMPRESS=WEBP", "-co", "WEBP_LOSSLESS=YES",
        "-co", "TILED=YES", "-co", "BLOCKXSIZE=32", "-co", "BLOCKYSIZE=32")

    # Photometric variants.
    add("byte_miniswhite", bases[("Byte", 1)], *GEO, "-co", "PHOTOMETRIC=MINISWHITE", "-co", "COMPRESS=LZW")
    add("bilevel_miniswhite", bases[("Byte", 1)], *GEO, "-scale", "0", "255", "0", "1", "-co", "NBITS=1",
        "-co", "PHOTOMETRIC=MINISWHITE")
    pal = os.path.join(work, "pal.vrt")
    run("gdal_translate", "-q", "-of", "VRT", bases[("Byte", 1)], pal)
    with open(pal) as f:
        vrt = f.read()
    ct = "<ColorInterp>Palette</ColorInterp><ColorTable>" + "".join(
        f'<Entry c1="{i}" c2="{255 - i}" c3="{(i * 7) % 256}" c4="255"/>' for i in range(256)) + "</ColorTable>"
    import re
    vrt = re.sub(r"<ColorInterp>[^<]*</ColorInterp>", "", vrt)
    vrt = re.sub(r"(<VRTRasterBand[^>]*>)", lambda m: m.group(1) + ct, vrt, count=1)
    with open(pal, "w") as f:
        f.write(vrt)
    add("byte_palette", pal, *GEO, "-co", "COMPRESS=DEFLATE")
    add("rgb_ycbcr_lzw_band", bases[("Byte", 3)], *GEO, "-co", "COMPRESS=LZW", "-co", "INTERLEAVE=BAND")

    # Georeferencing variants.
    add("pixelispoint", bases[("Int16", 1)], *GEO, "-mo", "AREA_OR_POINT=Point")
    add("geographic", bases[("Float32", 1)], "-a_srs", "EPSG:4326", "-a_ullr", "5.5", "48.2", "6.71", "47.26")
    add("webmercator", bases[("Byte", 1)], "-a_srs", "EPSG:3857", "-a_ullr", "1000000", "6000000", "1061000", "5953000")
    add("laea_europe", bases[("UInt16", 1)], "-a_srs", "EPSG:3035", "-a_ullr", "4321000", "3210000", "4382000", "3163000")
    add("rotated", bases[("Byte", 1)], "-a_srs", "EPSG:32632", "-a_gt", "500000", "25", "5", "5400000", "4", "-25")
    for name, srs, ul in (
        ("userdefined_tmerc", "+proj=tmerc +lat_0=0 +lon_0=9.5 +k=0.9996 +x_0=500000 +y_0=0 +datum=WGS84 +units=m",
         ("530000", "5400000")),
        ("userdefined_lcc_usft", "+proj=lcc +lat_0=33 +lon_0=-97 +lat_1=34 +lat_2=40 +x_0=600000 +y_0=0 "
         "+datum=NAD83 +units=us-ft", ("1900000", "800000")),
        ("userdefined_laea", "+proj=laea +lat_0=52 +lon_0=10 +x_0=4321000 +y_0=3210000 +ellps=GRS80 +units=m",
         ("4321000", "3210000")),
        ("userdefined_polar", "+proj=stere +lat_0=90 +lat_ts=70 +lon_0=-45 +x_0=0 +y_0=0 +datum=WGS84 +units=m",
         ("100000", "-1000000")),
        ("dhdn_gk3", "EPSG:31467", ("3500000", "5400000")),
        ("british_grid", "EPSG:27700", ("400000", "300000")),
    ):
        add(name, bases[("Byte", 1)], "-a_srs", srs, "-a_ullr", ul[0], ul[1],
            str(float(ul[0]) + W * 30), str(float(ul[1]) - H * 30))
    # Non-Greenwich prime meridian (Paris) and angular units (grads):
    # - ntf_paris_geographic_deg: user-defined datum on Clarke 1880 (IGN),
    #   no TOWGS84 key; PROJ applies no datum shift.
    # - ntf_paris_geographic_grad: EPSG:4807 (GeographicTypeGeoKey only, no
    #   TOWGS84 key); PROJ applies EPSG:8094 (Paris rotation + the EPSG:1193
    #   Helmert -168,-60,320).
    # - ntf_lambert2_userdefined: EPSG:27572 without its EPSG code, a
    #   user-defined LCC 1SP with parameters in grads on GeographicTypeGeoKey
    #   4807, plus an explicit TOWGS84 (GeogTOWGS84GeoKey -168,-60,320, the
    #   same Helmert), which PROJ applies.
    add("ntf_paris_geographic_deg", bases[("Byte", 1)], "-a_srs", "+proj=longlat +ellps=clrk80ign +pm=paris +no_defs",
        "-a_ullr", "0", "49", str(W * 0.02), str(49 - H * 0.02))
    add("ntf_paris_geographic_grad", bases[("Byte", 1)], "-a_srs", "EPSG:4807",
        "-a_ullr", "0", "54.5", str(W * 0.02), str(54.5 - H * 0.02))
    lambert2 = ('PROJCS["NTF (Paris) / Lambert zone II",GEOGCS["NTF (Paris)",'
                'DATUM["Nouvelle_Triangulation_Francaise_Paris",SPHEROID["Clarke 1880 (IGN)",6378249.2,293.466021293627,'
                'AUTHORITY["EPSG","7011"]],TOWGS84[-168,-60,320,0,0,0,0],AUTHORITY["EPSG","6807"]],'
                'PRIMEM["Paris",2.33722917,AUTHORITY["EPSG","8903"]],UNIT["grad",0.0157079632679489,AUTHORITY["EPSG","9105"]],'
                'AUTHORITY["EPSG","4807"]],PROJECTION["Lambert_Conformal_Conic_1SP"],PARAMETER["latitude_of_origin",52],'
                'PARAMETER["central_meridian",0],PARAMETER["scale_factor",0.99987742],PARAMETER["false_easting",600000],'
                'PARAMETER["false_northing",2200000],UNIT["metre",1,AUTHORITY["EPSG","9001"]],'
                'AXIS["Easting",EAST],AXIS["Northing",NORTH]]')
    add("ntf_lambert2_userdefined", bases[("Byte", 1)], "-a_srs", lambert2,
        "-a_ullr", "600000", "2430000", str(600000 + W * 30), str(2430000 - H * 30))
    add("nodata_int16", bases[("Int16", 1)], *GEO, "-a_nodata", "-30000")
    add("nodata_nan", bases[("Float32", 1)], *GEO, "-a_nodata", "nan")
    add("scale_offset", bases[("UInt16", 1)], *GEO, "-a_scale", "0.01", "-a_offset", "-100")
    add("no_georef", bases[("Byte", 1)])
    add("gcps", bases[("Byte", 1)], "-a_srs", "EPSG:4326", "-gcp", "0", "0", "5", "48", "-gcp", "61", "0", "6", "48",
        "-gcp", "0", "47", "5", "47", "-gcp", "61", "47", "6", "47.1")

    # Sparse file: no data written for empty blocks.
    # Reading beyond the source extent yields all-zero blocks, which
    # SPARSE_OK leaves unwritten (offset and byte count 0).
    add("sparse_nodata", bases[("Int16", 1)], "-srcwin", "0", "0", "96", "96", "-a_nodata", "0",
        "-a_srs", "EPSG:32632", "-a_ullr", "500000", "5400000", "502880", "5397120",
        "-co", "SPARSE_OK=TRUE", "-co", "TILED=YES", "-co", "BLOCKXSIZE=16", "-co", "BLOCKYSIZE=16")
    add("sparse_nodata_m999", bases[("Int16", 1)], "-srcwin", "0", "0", "96", "96", "-a_nodata", "-999",
        "-a_srs", "EPSG:32632", "-a_ullr", "500000", "5400000", "502880", "5397120",
        "-co", "SPARSE_OK=TRUE", "-co", "TILED=YES", "-co", "BLOCKXSIZE=16", "-co", "BLOCKYSIZE=16")

    # Cloud Optimized GeoTIFFs with overviews and an internal mask.
    big = write_envi(os.path.join(work, "big"), "UInt16", 1, seed=7)
    big_tif = os.path.join(work, "big.tif")
    run("gdal_translate", "-q", *GEO, "-outsize", "256", "200", "-r", "bilinear", big, big_tif)
    # Four window reads per COG (256 x 200 pixels in 64 x 64 tiles, overviews
    # of 128 x 100 and 64 x 50, all tiled 64 x 64): one across tile
    # boundaries and one at the right and bottom edge, which takes in the
    # short last tile row, in the full resolution image; one across the tile
    # boundaries of the first overview (its pixels 50..109 x 20..79) and one
    # at the edge of the second (its pixels 30..63 x 20..49).
    cog_windows = (
        ("crossing", None, (40, 30, 100, 70)),
        ("edge", None, (200, 150, 56, 50)),
        ("ovr1_crossing", 0, (100, 40, 120, 120)),
        ("ovr2_edge", 1, (120, 80, 136, 120)),
    )
    for c in ("LZW", "DEFLATE", "ZSTD"):
        add(f"cog_uint16_{c.lower()}", big_tif, "-of", "COG", "-co", f"COMPRESS={c}", "-co", "BLOCKSIZE=64",
            "-co", "OVERVIEW_RESAMPLING=NEAREST", ovr_ref=True, windows=cog_windows)
    add("cog_bigtiff", big_tif, "-of", "COG", "-co", "BIGTIFF=YES", "-co", "BLOCKSIZE=64", ovr_ref=True,
        windows=cog_windows)

    # Internal mask (GDAL_TIFF_INTERNAL_MASK) taken from a 0/255 second band
    # that masks out the left third and a few scattered pixels, plus
    # overviews with mask overviews.
    two = os.path.join(work, "two")
    with open(two + ".bin", "wb") as f:
        for y in range(H):
            for x in range(W):
                f.write(struct.pack("<B", value("Byte", x, y, 0, 3)))
        for y in range(H):
            for x in range(W):
                f.write(struct.pack("<B", 0 if x < W // 3 or (x * 7 + y * 3) % 23 == 0 else 255))
    with open(two + ".hdr", "w") as f:
        f.write(f"ENVI\nsamples = {W}\nlines = {H}\nbands = 2\nheader offset = 0\n"
                f"file type = ENVI Standard\ndata type = 1\ninterleave = bsq\nbyte order = 0\n")
    add("mask_internal", two + ".bin", *GEO, "-b", "1", "-mask", "2", "-co", "TILED=YES", "-co", "BLOCKXSIZE=16",
        "-co", "BLOCKYSIZE=16", "-co", "COMPRESS=DEFLATE",
        translate=("gdal_translate", "--config", "GDAL_TIFF_INTERNAL_MASK", "YES"),
        post=lambda t: run("gdaladdo", "-q", "--config", "GDAL_TIFF_INTERNAL_MASK", "YES", "-r", "nearest", t, "2", "4"))

    # Strip layout without RowsPerStrip / single strip.
    add("single_strip", bases[("Int32", 1)], *GEO, "-co", "BLOCKYSIZE=47", "-co", "COMPRESS=DEFLATE")
    # A large uncompressed single strip (read in chopped virtual strips).
    add("single_strip_uncompressed", big_tif, "-outsize", "400", "300", "-ot", "Byte", "-scale",
        "-co", "BLOCKYSIZE=300")

    sparse_bigtiff(OUT, work)

    write_manifest(cases, {})
    shutil.rmtree(work)
    print(f"{len(cases)} files written to {OUT}", file=sys.stderr)


if __name__ == "__main__":
    main()
