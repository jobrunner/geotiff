#!/usr/bin/env python3
"""Generate Lerc2 reference blobs for the Go decoder tests.

Run with a Python that has numpy and the official Esri "pylerc" package
(pip install numpy pylerc). The script calls the bundled libLerc directly via
ctypes so that it can encode for a specific Lerc2 codec version.

    python3 gen.py [--out DIR]

This writes DIR/gen/*.lerc2, DIR/gen/cases.json and DIR/esri/expected.json;
DIR defaults to this directory. The blobs in esri/ are always read from this
directory. The reference data is produced in the pinned reference
environment by scripts/regen.sh, with pylerc from testdata/requirements.txt.

Input images are produced from integer-only formulas (see pixel()) that are
re-implemented bit-exactly in lerc_test.go, so the Go test can verify the
decoded values against the original data (exact for lossless, within
maxZError for lossy) without storing the originals. In addition, each case
stores SHA-256 hashes of the output of the reference decoder
(lerc_decode_4D), with invalid pixels set to zero, which the Go decoder must
reproduce bit-exactly.
"""

import argparse
import ctypes as ct
import hashlib
import json
import os
import struct
import sys

import numpy as np
import lerc as _pylerc  # noqa: F401  (only used to locate libLerc)

# Private handle so that the argtypes set by pylerc do not interfere.
LIB = ct.CDLL(_pylerc._lerc.lercDll._name)
M64 = (1 << 64) - 1

DTYPES = ["int8", "uint8", "int16", "uint16", "int32", "uint32", "float32", "float64"]
NP = {n: np.dtype(n).newbyteorder("<") for n in DTYPES}
LOSSY = {"int8": 2, "uint8": 3, "int16": 5, "uint16": 7, "int32": 100, "uint32": 1000,
         "float32": 0.01, "float64": 0.001}

HERE = os.path.dirname(os.path.abspath(__file__))


def mix(seed, x, y, d):
    """splitmix64-style hash of the pixel coordinates (mirrored in Go)."""
    z = (seed * 1000003 + y * 7919 + x * 104729 + d * 15485863) & M64
    z = ((z ^ (z >> 30)) * 0xBF58476D1CE4E5B9) & M64
    z = ((z ^ (z >> 27)) * 0x94D049BB133111EB) & M64
    return z ^ (z >> 31)


def base(kind, seed, x, y, d):
    h = mix(seed, x, y, d)
    if kind == "smooth":
        return (x * x + 2 * x * y + 3 * y * y) // 4 + d * 50 + h % 5
    if kind == "noisy":
        return h % 1000003
    if kind == "segmented":
        return ((x // 6 + y // 5 + d) % 4) * 4099
    if kind == "const":
        return 77
    if kind == "constdepth":
        return 10 + d * 20
    if kind == "geometric":
        tz = 0
        while tz < 40 and not (h >> tz) & 1:
            tz += 1
        return tz * 3 + ((h >> 50) & 1)
    if kind == "cubic":  # leads to byte plane deltas in the lossless float codec
        return x * x * x * 7 + y * y * y * 5 + x * y * 11
    if kind == "offsetdepth":  # depth d = depth 0 + const (constant diff tiles)
        return (x * x + 2 * x * y + 3 * y * y) // 4 + h % 5 * (d == 0) + d * 5
    if kind == "corrdepth":  # depths strongly correlated (diff encoding)
        return (x * x + 2 * x * y + 3 * y * y) // 4 + d * 3 + (h % 3 if d else 0)
    raise ValueError(kind)


def pixel(dt, kind, seed, x, y, d):
    v = base(kind, seed, x, y, d)
    if dt == "int8":
        return (v % 256) - 128
    if dt == "uint8":
        return v % 256
    if dt == "int16":
        return (v * 7) % 65536 - 32768
    if dt == "uint16":
        return (v * 7) % 65536
    if dt == "int32":
        return (v * 100003) % (1 << 32) - (1 << 31)
    if dt == "uint32":
        return (v * 100003) % (1 << 32)
    if dt == "float32":
        return ((v * 3) % (1 << 22) - 1000) / 64.0
    if dt == "float64":
        return ((v * 1000003) % (1 << 40) - 123456) / 1024.0
    raise ValueError(dt)


def valid(mkind, seed, w, h, x, y):
    if mkind == "none":
        return True
    if mkind == "allinvalid":
        return False
    if mkind == "circle":
        cx, cy, r = w // 3, h // 2, min(w, h) // 4
        if (x - cx) ** 2 + (y - cy) ** 2 < r * r:
            return False
        return mix(seed + 99, x, y, 0) % 13 != 0
    if mkind == "sparse":
        return mix(seed + 7, x, y, 0) % 3 == 0
    raise ValueError(mkind)


def make_band(c, band):
    w, h, depth, dt = c["width"], c["height"], c["depth"], c["dataType"]
    seed = c["seed"] + band * 1000
    arr = np.zeros((h, w, depth), dtype=NP[dt])
    m = np.zeros((h, w), dtype=np.uint8)
    mseed = c["seed"] + (band * 31 if c.get("maskPerBand") else 0)
    for y in range(h):
        for x in range(w):
            m[y, x] = 1 if valid(c["mask"], mseed, w, h, x, y) else 0
            for d in range(depth):
                arr[y, x, d] = pixel(dt, c["kind"], seed, x, y, d)
    nd = c.get("noData")
    if nd is not None:  # mixed valid / noData samples inside valid pixels
        for y in range(h):
            for x in range(w):
                if mix(seed + 5, x, y, 0) % 9 == 0:
                    arr[y, x, 1] = nd
    if c.get("nan"):  # NaN instead of an explicit mask
        arr[m == 0, :] = np.nan
        m[:] = 1
    return arr, m


def encode(c):
    w, h, depth, nb = c["width"], c["height"], c["depth"], c["bands"]
    arrs, masks = zip(*[make_band(c, b) for b in range(nb)])
    data = np.ascontiguousarray(np.stack(arrs))
    mask = np.ascontiguousarray(np.stack(masks))
    has_mask = not mask.all()
    nmasks = 0
    if has_mask:
        nmasks = nb if c.get("maskPerBand") else 1
    pmask = mask[:nmasks].ctypes.data_as(ct.POINTER(ct.c_ubyte)) if nmasks else None
    dt = DTYPES.index(c["dataType"])
    size = data.nbytes * 2 + 4096
    out = ct.create_string_buffer(size)
    nw = ct.c_uint(0)
    pdata = data.ctypes.data_as(ct.c_void_p)
    if c.get("noData") is not None:
        uses = (ct.c_ubyte * nb)(*([1] * nb))
        ndv = (ct.c_double * nb)(*([c["noData"]] * nb))
        st = LIB.lerc_encode_4D(pdata, ct.c_uint(dt), depth, w, h, nb, nmasks, pmask,
                                ct.c_double(c["maxZError"]), out, ct.c_uint(size),
                                ct.byref(nw), uses, ndv)
    else:
        ver = c["encodeVersion"]
        st = LIB.lerc_encodeForVersion(pdata, ct.c_int(ver), ct.c_uint(dt), depth, w, h, nb,
                                       nmasks, pmask, ct.c_double(c["maxZError"]), out,
                                       ct.c_uint(size), ct.byref(nw))
    if st != 0:
        raise RuntimeError("encode failed %d for %s" % (st, c["name"]))
    blob = bytearray(out.raw[: nw.value])
    if c["version"] == 1:
        # Lerc2 v1 differs from v2 only by the absence of the Huffman mode for
        # 8-bit data; a v2 blob of another type is a valid v1 blob.
        assert c["dataType"] not in ("int8", "uint8")
        assert struct.unpack_from("<i", blob, 6)[0] == 2
        struct.pack_into("<i", blob, 6, 1)
    return bytes(blob)


def ref_decode(blob, c):
    """Decode with the reference library; returns per band (data, mask) bytes."""
    info = (ct.c_uint * 11)()
    rng = (ct.c_double * 3)()
    st = LIB.lerc_getBlobInfo(blob, ct.c_uint(len(blob)), info, rng, 11, 3)
    if st != 0:
        raise RuntimeError("getBlobInfo failed")
    version, dt, depth, w, h, nb = info[0], info[1], info[2], info[3], info[4], info[5]
    npdt = NP[DTYPES[dt]]
    data = np.zeros((nb, h, w, depth), dtype=npdt)
    mask = np.zeros((nb, h, w), dtype=np.uint8)
    uses = (ct.c_ubyte * nb)()
    ndv = (ct.c_double * nb)()
    st = LIB.lerc_decode_4D(blob, ct.c_uint(len(blob)), nb,
                            mask.ctypes.data_as(ct.POINTER(ct.c_ubyte)), depth, w, h, nb,
                            ct.c_uint(dt), data.ctypes.data_as(ct.c_void_p), uses, ndv)
    if st != 0:
        raise RuntimeError("decode failed %d" % st)
    bands = []
    for b in range(nb):
        d = data[b].copy()
        d[mask[b] == 0, :] = 0
        bands.append({
            "dataSha256": hashlib.sha256(d.tobytes()).hexdigest(),
            "maskSha256": hashlib.sha256(mask[b].tobytes()).hexdigest(),
            "allValid": bool(mask[b].all()),
            "usesNoData": bool(uses[b]),
            "noData": float(ndv[b]),
        })
    return {"version": version, "dataType": dt, "depth": depth, "width": w, "height": h,
            "bands": bands}


def cases():
    out = []

    def add(**kw):
        c = dict(width=21, height=18, depth=1, bands=1, kind="smooth", mask="none",
                 maxZError=0.0, seed=1)
        c.update(kw)
        c.setdefault("encodeVersion", c.get("version", 6))
        c.setdefault("version", c["encodeVersion"])
        if c["version"] == 1:
            c["encodeVersion"] = 2
        out.append(c)

    # Version x type x depth x mask x lossy matrix.
    for ver in (2, 3, 4, 5, 6):
        for dt in DTYPES:
            for depth in (1, 3):
                if depth > 1 and ver < 4:
                    continue
                for mk in ("none", "circle"):
                    for lossy in (False, True):
                        name = "v%d_%s_d%d_%s_%s" % (ver, dt, depth, mk, "lossy" if lossy else "lossless")
                        add(name=name, version=ver, dataType=dt, depth=depth, mask=mk,
                            maxZError=LOSSY[dt] if lossy else 0.0,
                            seed=len(out) + 1)
    # Lerc2 v1 (patched v2 blobs).
    for dt in ("int16", "uint32", "float32", "float64"):
        add(name="v1_%s_circle_lossless" % dt, version=1, dataType=dt, mask="circle", seed=500)
        add(name="v1_%s_none_lossy" % dt, version=1, dataType=dt, maxZError=LOSSY[dt], seed=501)
    # Special content.
    for ver in (2, 3, 4, 6):
        for dt in DTYPES:
            add(name="v%d_%s_const" % (ver, dt), version=ver, dataType=dt, kind="const")
            add(name="v%d_%s_allinvalid" % (ver, dt), version=ver, dataType=dt, mask="allinvalid")
            add(name="v%d_%s_noisy" % (ver, dt), version=ver, dataType=dt, kind="noisy",
                width=19, height=17, mask="sparse")
            add(name="v%d_%s_segmented" % (ver, dt), version=ver, dataType=dt, kind="segmented",
                mask="circle")
    for ver in (4, 5, 6):
        for dt in DTYPES:
            add(name="v%d_%s_constdepth" % (ver, dt), version=ver, dataType=dt, kind="constdepth",
                depth=3, mask="circle")
            add(name="v%d_%s_corrdepth" % (ver, dt), version=ver, dataType=dt, kind="corrdepth",
                depth=3, maxZError=LOSSY[dt] if dt.startswith("float") else 0.0)
    # Huffman for 8-bit data: delta Huffman (smooth), plain Huffman and long
    # codes that need the decode tree (geometric histogram).
    for ver in (2, 3, 4, 6):
        for dt in ("int8", "uint8"):
            add(name="v%d_%s_huff_smooth" % (ver, dt), version=ver, dataType=dt, width=64,
                height=48, mask="circle" if ver % 2 else "none")
            add(name="v%d_%s_huff_geometric" % (ver, dt), version=ver, dataType=dt,
                kind="geometric", width=128, height=128, mask="circle" if ver == 4 else "none")
            if ver >= 4:
                add(name="v%d_%s_huff_geometric_d3" % (ver, dt), version=ver, dataType=dt,
                    kind="geometric", depth=3, width=96, height=64,
                    mask="circle" if ver == 6 else "none")
    # Multiple bands (concatenated blobs) with shared and per-band masks.
    for ver in (3, 5, 6):
        for dt in ("uint8", "int16", "float32"):
            add(name="v%d_%s_3bands_sharedmask" % (ver, dt), version=ver, dataType=dt, bands=3,
                mask="circle")
            add(name="v%d_%s_3bands_maskperband" % (ver, dt), version=ver, dataType=dt, bands=3,
                mask="circle", maskPerBand=True, maxZError=LOSSY[dt])
    # Lossless float/double (v6 byte-plane Huffman), NaN handling, noData.
    for dt in ("float32", "float64"):
        for depth in (1, 3):
            add(name="v6_%s_d%d_fpl_smooth" % (dt, depth), dataType=dt, depth=depth, width=48,
                height=32)
            add(name="v6_%s_d%d_fpl_mask" % (dt, depth), dataType=dt, depth=depth, width=48,
                height=32, mask="circle")
        add(name="v6_%s_nan" % dt, dataType=dt, mask="circle", nan=True)
        add(name="v6_%s_nan_d3" % dt, dataType=dt, depth=3, mask="circle", nan=True,
            maxZError=LOSSY[dt])
        add(name="v6_%s_nan_3bands" % dt, dataType=dt, bands=3, mask="circle", nan=True,
            maskPerBand=True)
    add(name="v6_float32_fpl_cubic", dataType="float32", kind="cubic", width=128, height=64)
    for ver in (5, 6):
        for dt in ("uint8", "int16", "int32", "float32"):
            add(name="v%d_%s_offsetdepth" % (ver, dt), version=ver, dataType=dt,
                kind="offsetdepth", depth=3, mask="circle")
    for dt in ("int16", "float32", "float64"):
        add(name="v6_%s_nodata_d3" % dt, dataType=dt, depth=3, mask="circle", noData=-9999.0,
            maxZError=LOSSY[dt])
        add(name="v6_%s_nodata_d3_2bands" % dt, dataType=dt, depth=3, bands=2, mask="none",
            noData=-9999.0)
    return out


def main():
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--out", default=HERE, help="output directory (default: %(default)s)")
    out_dir = os.path.abspath(ap.parse_args().out)
    OUT = os.path.join(out_dir, "gen")
    os.makedirs(OUT, exist_ok=True)
    manifest = []
    total = 0
    for c in cases():
        blob = encode(c)
        ref = ref_decode(blob, c)
        assert ref["version"] == c["version"], (c["name"], ref["version"])
        fn = c["name"] + ".lerc2"
        with open(os.path.join(OUT, fn), "wb") as f:
            f.write(blob)
        total += len(blob)
        c = dict(c)
        c["file"] = fn
        c["ref"] = ref
        manifest.append(c)
    with open(os.path.join(OUT, "cases.json"), "w") as f:
        f.write("[\n" + ",\n".join(json.dumps(c, sort_keys=True, separators=(",", ":"))
                                    for c in manifest) + "\n]\n")
    # Reference hashes for the blobs from the Esri/lerc repository.
    esri = []
    edir = os.path.join(HERE, "esri")
    os.makedirs(os.path.join(out_dir, "esri"), exist_ok=True)
    for fn in sorted(os.listdir(edir)):
        if fn.endswith(".lerc2"):
            with open(os.path.join(edir, fn), "rb") as f:
                blob = f.read()
            esri.append({"file": fn, "ref": ref_decode(blob, None)})
    with open(os.path.join(out_dir, "esri", "expected.json"), "w") as f:
        json.dump(esri, f, indent=1, sort_keys=True)
    print("%d cases, %d bytes of blobs" % (len(manifest), total), file=sys.stderr)


if __name__ == "__main__":
    main()
